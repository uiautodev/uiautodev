package webserver

import (
	"net/http"
	"sort"
	"sync"
	"sync/atomic"
	"time"
)

const sessionIDPrefix = "s-"

// newDeviceSessionID returns an unguessable device session ID. The s- prefix
// keeps session URLs distinct from device IDs (a-, i-, h-, d-, m- and r-).
func newDeviceSessionID() string {
	return sessionIDPrefix + newSessionID()
}

// PresenceError carries the HTTP status and occupancy for a rejected presence
// operation.
type PresenceError struct {
	Status    int
	Code      string
	Message   string
	Occupancy Occupancy
}

func (e *PresenceError) Error() string { return e.Code }

type presenceSession struct {
	SessionID string
	Identity  Identity
	Source    AuthSource
	Mode      DeviceAccessMode
	StartedAt time.Time
	LastSeen  time.Time
	Remote    string
	UA        string
	kicks     map[int]func(reason string)
	// LeaseUntil is the deadline of the caller's explicit ttl lease. Before it
	// the idle sweeper leaves the session alone even without any request;
	// after it the regular idle_timeout rule applies again. The zero value
	// means no lease was ever requested.
	LeaseUntil time.Time
	// streams counts the websocket streams attached to the session. A session
	// with an open stream is activity even when it sends no HTTP requests, so
	// the idle sweeper leaves it alone.
	streams int
	// subscribers are the /stream/sessions/:id connections watching this
	// session. While any subscriber is attached the session stays alive; the
	// last disconnect schedules a grace-period release. subscriberGrace holds
	// the detach time so a page reload can reattach without ending the session.
	// Identities of subscribers from other accounts are the shared-link
	// viewers the applicant can see on the device page.
	subscribers map[int]sessionSubscriber
	// legacyAliases are the cookie/token derived session IDs of the identity
	// that acquired this session. They keep older internal lookups working; the
	// explicit session ID remains the only public device handle.
	legacyAliases map[string]struct{}
}

// sessionSubscriber is one event-stream connection watching a session. The
// identity is remembered so the applicant can see who joined through a shared
// link.
type sessionSubscriber struct {
	notify   func(SessionEvent)
	identity Identity
}

type devicePresence struct {
	sessions map[string]*presenceSession
}

// ownerRef identifies the cached forwarding port of one identity on a device.
type ownerRef struct {
	DeviceID   string
	IdentityID string
}

type evictionRecord struct {
	DeviceID string
	OwnerID  string
	Reason   SessionEndReason
	By       Occupant
	At       time.Time
}

// PresenceManager tracks device sessions in memory and mirrors the live ones
// to sessions.json, so a restart keeps the occupancy a user still holds.
type PresenceManager struct {
	mu         sync.Mutex
	devices    map[string]*devicePresence
	emptySince map[string]time.Time
	// emptyOwners tracks identities that left a device while other identities
	// still hold sessions there, so only their forwarded port is released.
	emptyOwners map[ownerRef]time.Time
	evicted     map[string]evictionRecord
	// subscriberGrace records sessions whose last event subscriber just left;
	// the session is released after releaseGrace unless a subscriber returns
	// or its owner renews first.
	subscriberGrace map[string]time.Time
	// identityStreams tracks open streams without a presence session (for
	// example when presence is disabled) so role changes and token resets can
	// still close existing connections.
	identityStreams map[streamOwner]map[int]func(string)
	onIdle          func(deviceID string)
	// onOwnerIdle releases one identity's cached port when that identity has no
	// session left on the device but the device itself is still in use.
	onOwnerIdle func(deviceID, identityID string)
	nextKickID  int
	now         func() time.Time

	// beforeIdleRelease is a test seam that runs after the sweeper decided to
	// release a device and before the idle claim is re-checked, so a concurrent
	// re-acquire can be reproduced deterministically. Nil in production.
	beforeIdleRelease func(deviceID string)

	stop chan struct{}
	once sync.Once

	// persistPath, persistDirty and persistWG drive the sessions.json mirror;
	// persistEvery is a test seam for the writer interval.
	persistMu      sync.Mutex
	persistPath    string
	persistDirty   atomic.Bool
	persistStarted bool
	persistBlocked atomic.Bool
	persistEvery   time.Duration
	persistWG      sync.WaitGroup
	// persistWriteMu serializes file writes so an explicit Flush and the
	// writer loop never race on the same file.
	persistWriteMu sync.Mutex
}

// NewPresenceManager creates an empty manager. onIdle is invoked (outside the
// lock) when a device becomes idle and its resource should be released.
func NewPresenceManager(onIdle func(deviceID string)) *PresenceManager {
	return &PresenceManager{
		devices:         make(map[string]*devicePresence),
		emptySince:      make(map[string]time.Time),
		emptyOwners:     make(map[ownerRef]time.Time),
		evicted:         make(map[string]evictionRecord),
		subscriberGrace: make(map[string]time.Time),
		identityStreams: make(map[streamOwner]map[int]func(string)),
		onIdle:          onIdle,
		now:             time.Now,
		stop:            make(chan struct{}),
	}
}

// Start launches the background sweeper. It is safe to call more than once.
func (m *PresenceManager) Start() {
	m.once.Do(func() {
		go func() {
			ticker := time.NewTicker(2 * time.Second)
			defer ticker.Stop()
			for {
				select {
				case <-m.stop:
					return
				case <-ticker.C:
					m.sweep(m.now())
				}
			}
		}()
	})
}

// Close stops the background sweeper and writes a final sessions.json.
func (m *PresenceManager) Close() {
	select {
	case <-m.stop:
	default:
		close(m.stop)
	}
	m.persistWG.Wait()
}

func (m *PresenceManager) sessionLocked(deviceID, sessionID string) *presenceSession {
	if device := m.devices[deviceID]; device != nil {
		if session := device.sessions[sessionID]; session != nil {
			return session
		}
		for _, session := range device.sessions {
			if _, ok := session.legacyAliases[sessionID]; ok {
				return session
			}
		}
	}
	return nil
}

// recordAliasLocked remembers a legacy cookie/token session ID for the session.
func recordAliasLocked(session *presenceSession, alias string) {
	if alias == "" || session == nil {
		return
	}
	if session.legacyAliases == nil {
		session.legacyAliases = make(map[string]struct{})
	}
	session.legacyAliases[alias] = struct{}{}
}

// storeTombstoneLocked records an ended session under its explicit ID and its
// legacy aliases so both lookups can report why the session is gone.
func (m *PresenceManager) storeTombstoneLocked(session *presenceSession, record evictionRecord) {
	m.evicted[session.SessionID] = record
	for alias := range session.legacyAliases {
		m.evicted[alias] = record
	}
}

// sessionByIdentityLocked returns the identity's one session on a device.
func (m *PresenceManager) sessionByIdentityLocked(deviceID, identityID string) *presenceSession {
	device := m.devices[deviceID]
	if device == nil {
		return nil
	}
	for _, session := range device.sessions {
		if session.Identity.ID == identityID {
			return session
		}
	}
	return nil
}

// locateSessionLocked finds a live session by ID across devices.
func (m *PresenceManager) locateSessionLocked(sessionID string) (string, *presenceSession) {
	for deviceID, device := range m.devices {
		if session := device.sessions[sessionID]; session != nil {
			return deviceID, session
		}
	}
	return "", nil
}

// Mode returns the access mode of an existing session, if any.
func (m *PresenceManager) Mode(deviceID, sessionID string) (DeviceAccessMode, bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if session := m.sessionLocked(deviceID, sessionID); session != nil {
		return session.Mode, true
	}
	return "", false
}

// Eviction returns a preemption notice for the session, if it was preempted
// within the retention window.
func (m *PresenceManager) Eviction(deviceID, sessionID string) *Notice {
	m.mu.Lock()
	defer m.mu.Unlock()
	record, ok := m.evicted[sessionID]
	if !ok || record.DeviceID != deviceID {
		return nil
	}
	occ := record.By
	return &Notice{Reason: string(record.Reason), By: occ, At: record.At}
}

// SessionDevice returns the device behind a live session ID.
func (m *PresenceManager) SessionDevice(sessionID string) (string, bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if deviceID, session := m.locateSessionLocked(sessionID); session != nil {
		return deviceID, true
	}
	if record, ok := m.evicted[sessionID]; ok {
		return record.DeviceID, true
	}
	return "", false
}

// ResolveSessionDevice validates an explicit session ID and returns its device
// and mode for MCP tools, which address devices only through a session ID.
func (m *PresenceManager) ResolveSessionDevice(sessionID, ownerID string) (string, DeviceAccessMode, *PresenceError) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if device, session := m.locateSessionLocked(sessionID); session != nil {
		if session.Identity.ID != ownerID {
			return "", "", &PresenceError{Status: http.StatusForbidden, Code: "session_forbidden", Message: "session belongs to another user", Occupancy: freeOccupancy(device)}
		}
		session.LastSeen = m.now()
		delete(m.subscriberGrace, sessionID)
		m.markPersist()
		return device, session.Mode, nil
	}
	if record, ok := m.evicted[sessionID]; ok {
		if record.OwnerID != "" && record.OwnerID != ownerID {
			return "", "", &PresenceError{Status: http.StatusForbidden, Code: "session_forbidden", Message: "session belongs to another user", Occupancy: freeOccupancy(record.DeviceID)}
		}
		occ := m.sessionEndedOccupancy(record)
		if record.Reason == SessionEndPreempted {
			return "", "", &PresenceError{Status: http.StatusConflict, Code: "preempted", Message: "device session was preempted", Occupancy: occ}
		}
		return "", "", &PresenceError{Status: http.StatusGone, Code: "session_ended", Message: string(record.Reason), Occupancy: occ}
	}
	return "", "", &PresenceError{Status: http.StatusNotFound, Code: "session_not_found", Message: "session not found", Occupancy: freeOccupancy("")}
}

// Acquire creates or refreshes a session, optionally taking the device over
// from the current controller. The session keeps whatever lease it already
// holds; ttl > 0 (see acquire) establishes or renews an explicit lease.
func (m *PresenceManager) Acquire(
	deviceID string,
	identity requestIdentity,
	mode DeviceAccessMode,
	takeover bool,
	remote, ua string,
) (Occupancy, *PresenceError) {
	return m.acquire(deviceID, identity, mode, takeover, remote, ua, 0)
}

// acquire is Acquire with an explicit lease ttl. ttl > 0 sets the session's
// lease deadline to now + ttl; ttl <= 0 leaves the existing lease untouched, so
// a heartbeat that omits ttl neither extends nor clears a lease the caller
// asked for earlier.
func (m *PresenceManager) acquire(
	deviceID string,
	identity requestIdentity,
	mode DeviceAccessMode,
	takeover bool,
	remote, ua string,
	ttl time.Duration,
) (Occupancy, *PresenceError) {
	return m.acquireWithDefault(deviceID, identity, mode, takeover, remote, ua, ttl, 0)
}

func (m *PresenceManager) acquireWithDefault(
	deviceID string,
	identity requestIdentity,
	mode DeviceAccessMode,
	takeover bool,
	remote, ua string,
	ttl, defaultTTL time.Duration,
) (Occupancy, *PresenceError) {
	cfg := getAccessConfig().Presence
	now := m.now()

	var kicks []func(string)
	var subEvents []func()
	var ownerReleases []ownerRef
	structural := false

	m.mu.Lock()

	existing := m.sessionByIdentityLocked(deviceID, identity.Identity.ID)

	if mode == AccessModeControl && isObserverIdentity(&identity.Identity) {
		occ := m.occupancyLocked(deviceID, &identity.Identity, sessionIDOf(existing), cfg)
		m.mu.Unlock()
		return occ, &PresenceError{
			Status:    http.StatusForbidden,
			Code:      "readonly",
			Message:   "observer role is read-only",
			Occupancy: occ,
		}
	}
	if cfg.Enabled {
		if mode == AccessModeControl && !canOccupyDevice(&identity.Identity) {
			occ := m.occupancyLocked(deviceID, &identity.Identity, sessionIDOf(existing), cfg)
			m.mu.Unlock()
			return occ, &PresenceError{
				Status:    http.StatusForbidden,
				Code:      "nickname_required",
				Message:   "nickname required to occupy devices",
				Occupancy: occ,
			}
		}
		if mode == AccessModeReadOnly && !cfg.AllowObservers {
			occ := m.occupancyLocked(deviceID, &identity.Identity, sessionIDOf(existing), cfg)
			m.mu.Unlock()
			return occ, &PresenceError{Status: http.StatusLocked, Code: "device_busy", Message: "observers are disabled", Occupancy: occ}
		}
		if mode == AccessModeControl {
			device := m.devices[deviceID]
			var others []*presenceSession
			if device != nil {
				for _, session := range device.sessions {
					if session.Mode == AccessModeControl && session.Identity.ID != identity.Identity.ID {
						others = append(others, session)
					}
				}
			}
			if len(others) > 0 {
				if !takeover || !canTakeover(&identity.Identity, cfg) {
					occ := m.occupancyLocked(deviceID, &identity.Identity, sessionIDOf(existing), cfg)
					m.mu.Unlock()
					return occ, &PresenceError{Status: http.StatusLocked, Code: "device_busy", Message: "device is controlled by another user", Occupancy: occ}
				}
				structural = true
				by := occupantFromSessions(identity.Identity, 1, now)
				evictedIdentities := make(map[string]struct{})
				for _, session := range others {
					delete(device.sessions, session.SessionID)
					evictedIdentities[session.Identity.ID] = struct{}{}
					m.storeTombstoneLocked(session, evictionRecord{
						DeviceID: deviceID,
						OwnerID:  session.Identity.ID,
						Reason:   SessionEndPreempted,
						By:       by,
						At:       now,
					})
					for _, kick := range session.kicks {
						kicks = append(kicks, kick)
					}
					subEvents = append(subEvents, notifySessionSubscribers(session, SessionEvent{
						Type:      "session_ended",
						SessionID: session.SessionID,
						DeviceID:  deviceID,
						Reason:    SessionEndPreempted,
						By:        &by,
					})...)
				}
				for identityID := range evictedIdentities {
					if m.hasIdentitySessionsLocked(deviceID, identityID) {
						continue
					}
					ownerReleases = append(ownerReleases, ownerRef{DeviceID: deviceID, IdentityID: identityID})
				}
			}
		}
	}

	device := m.devices[deviceID]
	if device == nil {
		device = &devicePresence{sessions: make(map[string]*presenceSession)}
		m.devices[deviceID] = device
	}
	existing = m.sessionByIdentityLocked(deviceID, identity.Identity.ID)
	modeChanged := false
	if existing == nil {
		structural = true
		session := &presenceSession{
			SessionID:   newDeviceSessionID(),
			Identity:    identity.Identity,
			Source:      identity.Source,
			Mode:        mode,
			StartedAt:   now,
			LastSeen:    now,
			Remote:      remote,
			UA:          ua,
			kicks:       make(map[int]func(string)),
			subscribers: make(map[int]sessionSubscriber),
		}
		recordAliasLocked(session, identity.SessionID)
		effectiveTTL := ttl
		if effectiveTTL <= 0 {
			effectiveTTL = defaultTTL
		}
		if effectiveTTL > 0 {
			session.LeaseUntil = now.Add(effectiveTTL)
		}
		device.sessions[session.SessionID] = session
		existing = session
	} else {
		// A read-only request reuses an existing control session without
		// downgrading it (an embed opened by the controller shares its session).
		if !(existing.Mode == AccessModeControl && mode == AccessModeReadOnly) {
			if existing.Mode != mode {
				modeChanged = true
				structural = true
			}
			existing.Mode = mode
		}
		existing.LastSeen = now
		existing.Identity = identity.Identity
		existing.Source = identity.Source
		recordAliasLocked(existing, identity.SessionID)
		existing.Remote = remote
		existing.UA = ua
		effectiveTTL := ttl
		if effectiveTTL <= 0 && existing.LeaseUntil.IsZero() {
			effectiveTTL = defaultTTL
		}
		if effectiveTTL > 0 {
			existing.LeaseUntil = now.Add(effectiveTTL)
		}
	}
	delete(m.subscriberGrace, existing.SessionID)
	delete(m.emptySince, deviceID)
	delete(m.emptyOwners, ownerRef{DeviceID: deviceID, IdentityID: identity.ID})

	occ := m.occupancyLocked(deviceID, &identity.Identity, existing.SessionID, cfg)
	if !cfg.Enabled {
		// Presence is disabled in the desktop app: sessions exist so every
		// device request/stream can still be addressed by session_id, but
		// there is no occupancy conflict or resource limit.
		occ = Occupancy{
			DeviceID:   deviceID,
			State:      OccupancyFree,
			Takeover:   cfg.Takeover,
			Policy:     cfg.Takeover,
			CanObserve: cfg.AllowObservers,
			SessionID:  existing.SessionID,
			Mode:       existing.Mode,
		}
	}
	if modeChanged && existing != nil {
		occCopy := occ
		mode := existing.Mode
		ev := SessionEvent{
			Type:      "session_updated",
			SessionID: existing.SessionID,
			DeviceID:  deviceID,
			Mode:      mode,
			Occupancy: &occCopy,
		}
		subEvents = append(subEvents, notifySessionSubscribers(existing, ev)...)
	}
	m.mu.Unlock()

	for _, kick := range kicks {
		kick("device taken over by " + identity.Name)
	}
	for _, fn := range subEvents {
		fn()
	}
	for _, ref := range ownerReleases {
		if !m.claimOwnerRelease(ref) {
			continue
		}
		if m.onOwnerIdle != nil {
			m.onOwnerIdle(ref.DeviceID, ref.IdentityID)
		}
	}
	if structural {
		m.markPersistNow()
	} else {
		m.markPersist()
	}
	return occ, nil
}

func sessionIDOf(session *presenceSession) string {
	if session == nil {
		return ""
	}
	return session.SessionID
}

// notifySessionSubscribers builds one callback that delivers ev to every
// subscriber currently watching the session. Occupancy carried by the event is
// tagged per subscriber so a shared-link viewer keeps its viewer-only view.
func notifySessionSubscribers(session *presenceSession, ev SessionEvent) []func() {
	return notifySessionSubscribersExcept(session, ev, 0)
}

// notifySessionSubscribersExcept is notifySessionSubscribers that skips one
// subscriber, used to keep the event that announces a new viewer away from
// that viewer's own stream.
func notifySessionSubscribersExcept(session *presenceSession, ev SessionEvent, except int) []func() {
	if len(session.subscribers) == 0 {
		return nil
	}
	subs := make([]sessionSubscriber, 0, len(session.subscribers))
	for id, sub := range session.subscribers {
		if id == except {
			continue
		}
		subs = append(subs, sub)
	}
	if len(subs) == 0 {
		return nil
	}
	return []func(){
		func() {
			for _, sub := range subs {
				event := ev
				if ev.Occupancy != nil {
					occ := *ev.Occupancy
					occ.Shared = sub.identity.ID != "" && sub.identity.ID != session.Identity.ID
					event.Occupancy = &occ
				}
				sub.notify(event)
			}
		},
	}
}

// sessionViewersLocked aggregates the identities watching the session through
// a shared link. The applicant's own tabs are not viewers. Caller holds m.mu.
func (m *PresenceManager) sessionViewersLocked(session *presenceSession) []Occupant {
	if session == nil || len(session.subscribers) == 0 {
		return nil
	}
	now := m.now()
	byID := make(map[string]*Occupant, len(session.subscribers))
	for _, sub := range session.subscribers {
		id := sub.identity.ID
		if id == "" || id == session.Identity.ID {
			continue
		}
		occupant := byID[id]
		if occupant == nil {
			viewer := occupantFromSessions(sub.identity, 0, now)
			occupant = &viewer
			byID[id] = occupant
		}
		occupant.Sessions++
	}
	if len(byID) == 0 {
		return nil
	}
	out := make([]Occupant, 0, len(byID))
	for _, occupant := range byID {
		out = append(out, *occupant)
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Name != out[j].Name {
			return out[i].Name < out[j].Name
		}
		return out[i].ID < out[j].ID
	})
	return out
}

// announceSessionViewers delivers a session_updated event carrying the current
// viewer list to everyone watching the session. Callbacks run outside the lock.
func (m *PresenceManager) announceSessionViewers(sessionID string) {
	cfg := getAccessConfig().Presence
	m.mu.Lock()
	deviceID, session := m.locateSessionLocked(sessionID)
	if session == nil {
		m.mu.Unlock()
		return
	}
	occ := m.occupancyLocked(deviceID, &session.Identity, sessionID, cfg)
	ev := SessionEvent{
		Type:      "session_updated",
		SessionID: sessionID,
		DeviceID:  deviceID,
		Mode:      session.Mode,
		Occupancy: &occ,
	}
	notifies := notifySessionSubscribers(session, ev)
	m.mu.Unlock()
	for _, notify := range notifies {
		notify()
	}
}

// AcquireAuto implements the fallback used by requests that carry no explicit
// presence intent: take control when the device is free, otherwise observe when
// observers are allowed. Anonymous callers without a nickname are never made
// controllers; they can only observe.
func (m *PresenceManager) AcquireAuto(
	deviceID string,
	identity requestIdentity,
	remote, ua string,
) (Occupancy, *PresenceError) {
	if isObserverIdentity(&identity.Identity) || !canOccupyDevice(&identity.Identity) {
		return m.Acquire(deviceID, identity, AccessModeReadOnly, false, remote, ua)
	}
	occ, err := m.Acquire(deviceID, identity, AccessModeControl, false, remote, ua)
	if err == nil {
		return occ, nil
	}
	if err.Code == "device_busy" && getAccessConfig().Presence.AllowObservers {
		return m.Acquire(deviceID, identity, AccessModeReadOnly, false, remote, ua)
	}
	return occ, err
}

// Touch refreshes the last-seen time of a session.
func (m *PresenceManager) Touch(deviceID, sessionID string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if session := m.sessionLocked(deviceID, sessionID); session != nil {
		session.LastSeen = m.now()
		delete(m.subscriberGrace, sessionID)
		m.markPersist()
	}
}

// HasDeviceSessions reports whether any identity currently has a session on
// the device. It lets the cluster release only devices that are really in use
// when their slave goes offline, instead of invoking the release callback and
// its forwarding-port cleanup for the whole cached inventory.
func (m *PresenceManager) HasDeviceSessions(deviceID string) bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	device := m.devices[deviceID]
	return device != nil && len(device.sessions) > 0
}

// SessionSummary is one live device session held by an identity. It is the
// MCP view of "devices I have already acquired".
type SessionSummary struct {
	DeviceID  string
	SessionID string
	Mode      DeviceAccessMode
	// ExpiresAt is the sweeper deadline, omitted while a stream or event
	// subscription keeps the session alive.
	ExpiresAt *time.Time
}

// SessionsByIdentity returns the live sessions held by identityID, sorted by
// device ID so MCP callers get a stable listing.
func (m *PresenceManager) SessionsByIdentity(identityID string) []SessionSummary {
	cfg := getAccessConfig().Presence
	m.mu.Lock()
	defer m.mu.Unlock()
	sessions := make([]SessionSummary, 0)
	for deviceID, device := range m.devices {
		for _, session := range device.sessions {
			if session.Identity.ID != identityID {
				continue
			}
			summary := SessionSummary{
				DeviceID:  deviceID,
				SessionID: session.SessionID,
				Mode:      session.Mode,
			}
			if session.streams == 0 && len(session.subscribers) == 0 {
				expires := session.LastSeen.Add(cfg.IdleTimeout.Duration())
				if session.LeaseUntil.After(expires) {
					expires = session.LeaseUntil
				}
				summary.ExpiresAt = &expires
			}
			sessions = append(sessions, summary)
		}
	}
	sort.Slice(sessions, func(i, j int) bool {
		return sessions[i].DeviceID < sessions[j].DeviceID
	})
	return sessions
}

// HasSessions reports whether an identity still has a presence session on the
// device. The device cache uses it to keep that identity's forwarding port
// alive while it is occupied, even past the fallback cache timeout; another
// identity observing the device must not extend a released user's port.
func (m *PresenceManager) HasSessions(deviceID, identityID string) bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.hasIdentitySessionsLocked(deviceID, identityID)
}

// hasIdentitySessionsLocked reports whether the identity still has a session
// on the device. Caller must hold m.mu.
func (m *PresenceManager) hasIdentitySessionsLocked(deviceID, identityID string) bool {
	device := m.devices[deviceID]
	if device == nil {
		return false
	}
	for _, session := range device.sessions {
		if session.Identity.ID == identityID {
			return true
		}
	}
	return false
}

// Release removes one session and closes its streams. When the last session
// leaves, the device enters the release grace period.
func (m *PresenceManager) Release(deviceID, sessionID string) {
	m.releaseWithReason(deviceID, sessionID, SessionEndStopped, nil)
}

// ReleaseByIdentity ends the identity's current session on a device, if any.
func (m *PresenceManager) ReleaseByIdentity(deviceID, identityID string) {
	m.mu.Lock()
	device := m.devices[deviceID]
	var sessionID string
	if device != nil {
		for id, session := range device.sessions {
			if session.Identity.ID == identityID {
				sessionID = id
				break
			}
		}
	}
	m.mu.Unlock()
	if sessionID != "" {
		m.releaseWithReason(deviceID, sessionID, SessionEndStopped, nil)
	}
}

// releaseWithReason ends a session, records a tombstone for ended-session
// responses and notifies event subscribers before closing them.
func (m *PresenceManager) releaseWithReason(deviceID, sessionID string, reason SessionEndReason, by *Occupant) {
	now := m.now()
	var kicks []func(string)
	var events []func()
	m.mu.Lock()
	device := m.devices[deviceID]
	if device == nil {
		m.mu.Unlock()
		return
	}
	session := m.sessionLocked(deviceID, sessionID)
	if session == nil {
		m.mu.Unlock()
		return
	}
	sessionID = session.SessionID
	for _, kick := range session.kicks {
		kicks = append(kicks, kick)
	}
	tombstone := evictionRecord{DeviceID: deviceID, OwnerID: session.Identity.ID, Reason: reason, At: now}
	if by != nil {
		tombstone.By = *by
	}
	m.storeTombstoneLocked(session, tombstone)
	delete(m.subscriberGrace, sessionID)
	events = append(events, notifySessionSubscribers(session, SessionEvent{
		Type:      "session_ended",
		SessionID: sessionID,
		DeviceID:  deviceID,
		Reason:    reason,
		By:        by,
	})...)
	delete(device.sessions, sessionID)
	if len(device.sessions) == 0 {
		delete(m.devices, deviceID)
		m.emptySince[deviceID] = now
	}
	// If the identity still has another session (another tab) the device stays
	// its own; otherwise its port is released after the grace period even when
	// an observer of another identity keeps the device entry alive.
	if !m.hasIdentitySessionsLocked(deviceID, session.Identity.ID) {
		m.emptyOwners[ownerRef{DeviceID: deviceID, IdentityID: session.Identity.ID}] = now
	}
	m.mu.Unlock()
	m.markPersistNow()

	for _, kick := range kicks {
		kick("device session released")
	}
	for _, fn := range events {
		fn()
	}
}

func (m *PresenceManager) ApplyUserRoleChange(identityID string, role TokenRole) {
	var kicks []func(string)
	var events []func()
	cfg := getAccessConfig().Presence
	m.mu.Lock()
	for deviceID, device := range m.devices {
		for _, session := range device.sessions {
			if session.Identity.ID != identityID {
				continue
			}
			session.Identity.TokenRole = role
			if role == TokenRoleObserver && session.Mode == AccessModeControl {
				session.Mode = AccessModeReadOnly
				for _, kick := range session.kicks {
					kicks = append(kicks, kick)
				}
				occ := m.occupancyLocked(deviceID, &session.Identity, session.SessionID, cfg)
				ec := occ
				events = append(events, notifySessionSubscribers(session, SessionEvent{
					Type:      "session_updated",
					SessionID: session.SessionID,
					DeviceID:  deviceID,
					Mode:      session.Mode,
					Occupancy: &ec,
				})...)
			}
		}
	}
	if role == TokenRoleObserver {
		for owner, streams := range m.identityStreams {
			if owner.IdentityID != identityID {
				continue
			}
			for _, kick := range streams {
				kicks = append(kicks, kick)
			}
			delete(m.identityStreams, owner)
		}
	}
	m.mu.Unlock()
	m.markPersistNow()

	for _, kick := range kicks {
		kick("role changed to observer")
	}
	for _, fn := range events {
		fn()
	}
}

// ReleaseTokenSessions removes every session that authenticated with an API or
// user token for identityID and closes its streams. Sessions for the same user
// from a browser login or trusted proxy stay intact.
func (m *PresenceManager) ReleaseTokenSessions(identityID string) {
	type sessionRef struct{ deviceID, sessionID string }
	var refs []sessionRef
	var kicks []func(string)
	m.mu.Lock()
	for deviceID, device := range m.devices {
		for sessionID, session := range device.sessions {
			if session.Identity.ID == identityID && session.Source == AuthSourceToken {
				refs = append(refs, sessionRef{deviceID, sessionID})
			}
		}
	}
	for owner, streams := range m.identityStreams {
		if owner.IdentityID != identityID || owner.Source != AuthSourceToken {
			continue
		}
		for _, kick := range streams {
			kicks = append(kicks, kick)
		}
		delete(m.identityStreams, owner)
	}
	m.mu.Unlock()

	for _, kick := range kicks {
		kick("token reset")
	}
	for _, ref := range refs {
		m.releaseWithReason(ref.deviceID, ref.sessionID, SessionEndTokenRevoked, nil)
	}
}

// ReleaseOfflineDevice removes every session of a device whose slave just went
// offline. Unlike ReleaseDevice it releases each identity's cached forwarding
// port through onOwnerIdle instead of onIdle: the latter also closes the slave
// endpoint, which would block on an unreachable slave and delay releasing the
// remaining devices.
func (m *PresenceManager) ReleaseOfflineDevice(deviceID string) {
	var kicks []func(string)
	var events []func()
	now := m.now()
	identities := make(map[string]struct{})
	m.mu.Lock()
	device := m.devices[deviceID]
	if device != nil {
		for sessionID, session := range device.sessions {
			for _, kick := range session.kicks {
				kicks = append(kicks, kick)
			}
			identities[session.Identity.ID] = struct{}{}
			m.storeTombstoneLocked(session, evictionRecord{DeviceID: deviceID, OwnerID: session.Identity.ID, Reason: SessionEndDeviceOffline, At: now})
			delete(m.subscriberGrace, sessionID)
			events = append(events, notifySessionSubscribers(session, SessionEvent{
				Type:      "session_ended",
				SessionID: sessionID,
				DeviceID:  deviceID,
				Reason:    SessionEndDeviceOffline,
			})...)
		}
		delete(m.devices, deviceID)
	}
	delete(m.emptySince, deviceID)
	for ref := range m.emptyOwners {
		if ref.DeviceID == deviceID {
			delete(m.emptyOwners, ref)
		}
	}
	m.mu.Unlock()
	m.markPersistNow()

	for _, kick := range kicks {
		kick("device offline")
	}
	for _, fn := range events {
		fn()
	}
	for identityID := range identities {
		if m.onOwnerIdle != nil {
			m.onOwnerIdle(deviceID, identityID)
		}
	}
}

// ReleaseDevice forcefully removes every session of a device and releases the
// device resource immediately.
func (m *PresenceManager) ReleaseDevice(deviceID string) {
	var kicks []func(string)
	var events []func()
	now := m.now()
	m.mu.Lock()
	device := m.devices[deviceID]
	if device != nil {
		for sessionID, session := range device.sessions {
			for _, kick := range session.kicks {
				kicks = append(kicks, kick)
			}
			m.storeTombstoneLocked(session, evictionRecord{DeviceID: deviceID, OwnerID: session.Identity.ID, Reason: SessionEndDeviceReset, At: now})
			delete(m.subscriberGrace, sessionID)
			events = append(events, notifySessionSubscribers(session, SessionEvent{
				Type:      "session_ended",
				SessionID: sessionID,
				DeviceID:  deviceID,
				Reason:    SessionEndDeviceReset,
			})...)
		}
		delete(m.devices, deviceID)
	}
	delete(m.emptySince, deviceID)
	for ref := range m.emptyOwners {
		if ref.DeviceID == deviceID {
			delete(m.emptyOwners, ref)
		}
	}
	m.mu.Unlock()
	m.markPersistNow()

	for _, kick := range kicks {
		kick("device released")
	}
	for _, fn := range events {
		fn()
	}
	if m.onIdle != nil {
		m.onIdle(deviceID)
	}
}

// sweep reaps idle sessions, releases grace-expired devices and drops old
// eviction notices. Callbacks run outside the lock.
func (m *PresenceManager) sweep(now time.Time) {
	cfg := getAccessConfig().Presence
	idle := cfg.IdleTimeout.Duration()

	var kicks []func(string)
	var releases []string
	var ownerReleases []ownerRef
	var events []func()

	m.mu.Lock()
	// changed records whether the sweep removed anything, so an idle server
	// does not rewrite sessions.json every tick.
	changed := false
	// Release sessions whose last event subscriber left after the grace
	// period. This runs even when presence is disabled (desktop app): closing
	// the last device tab ends the session there too.
	for sessionID, since := range m.subscriberGrace {
		if now.Sub(since) < releaseGrace {
			continue
		}
		delete(m.subscriberGrace, sessionID)
		deviceID, session := m.locateSessionLocked(sessionID)
		if session == nil || len(session.subscribers) > 0 {
			continue
		}
		m.storeTombstoneLocked(session, evictionRecord{DeviceID: deviceID, OwnerID: session.Identity.ID, Reason: SessionEndReleased, At: now})
		for _, kick := range session.kicks {
			kicks = append(kicks, kick)
		}
		events = append(events, notifySessionSubscribers(session, SessionEvent{
			Type: "session_ended", SessionID: sessionID, DeviceID: deviceID, Reason: SessionEndReleased,
		})...)
		delete(m.devices[deviceID].sessions, sessionID)
		changed = true
		if len(m.devices[deviceID].sessions) == 0 {
			delete(m.devices, deviceID)
			m.emptySince[deviceID] = now
		}
		m.emptyOwners[ownerRef{DeviceID: deviceID, IdentityID: session.Identity.ID}] = now
	}

	if cfg.Enabled {
		for deviceID, device := range m.devices {
			idleReaped := false
			idleIdentities := make(map[string]struct{})
			for sessionID, session := range device.sessions {
				// An open stream or event subscription is activity: such a
				// session must not be reaped just because it sends no HTTP
				// requests.
				if session.streams > 0 || len(session.subscribers) > 0 {
					continue
				}
				// A lease beats the idle rule: the session is reaped only after
				// the lease expired AND it went idle, i.e. its effective deadline
				// is max(leaseUntil, lastSeen + idle).
				if now.After(session.LeaseUntil) && now.Sub(session.LastSeen) > idle {
					m.storeTombstoneLocked(session, evictionRecord{DeviceID: deviceID, OwnerID: session.Identity.ID, Reason: SessionEndExpired, At: now})
					delete(device.sessions, sessionID)
					changed = true
					idleReaped = true
					idleIdentities[session.Identity.ID] = struct{}{}
					for _, kick := range session.kicks {
						kicks = append(kicks, kick)
					}
				}
			}
			if len(device.sessions) == 0 {
				delete(m.devices, deviceID)
				for ref := range m.emptyOwners {
					if ref.DeviceID == deviceID {
						delete(m.emptyOwners, ref)
					}
				}
				if idleReaped {
					releases = append(releases, deviceID)
				}
				continue
			}
			for identityID := range idleIdentities {
				if m.hasIdentitySessionsLocked(deviceID, identityID) {
					continue
				}
				ref := ownerRef{DeviceID: deviceID, IdentityID: identityID}
				delete(m.emptyOwners, ref)
				ownerReleases = append(ownerReleases, ref)
			}
		}
		for deviceID, since := range m.emptySince {
			if now.Sub(since) < releaseGrace {
				continue
			}
			delete(m.emptySince, deviceID)
			changed = true
			if _, active := m.devices[deviceID]; !active {
				releases = append(releases, deviceID)
			}
		}
		for ref, since := range m.emptyOwners {
			if now.Sub(since) < releaseGrace {
				continue
			}
			delete(m.emptyOwners, ref)
			changed = true
			if m.hasIdentitySessionsLocked(ref.DeviceID, ref.IdentityID) {
				continue
			}
			ownerReleases = append(ownerReleases, ref)
		}
	}
	for sessionID, record := range m.evicted {
		if now.Sub(record.At) > evictionTTL {
			delete(m.evicted, sessionID)
		}
	}
	m.mu.Unlock()
	if changed {
		m.markPersistNow()
	}

	for _, kick := range kicks {
		kick("device released after idle timeout")
	}
	for _, fn := range events {
		fn()
	}
	for _, deviceID := range releases {
		if m.beforeIdleRelease != nil {
			m.beforeIdleRelease(deviceID)
		}
		if !m.claimIdleRelease(deviceID) {
			continue
		}
		if m.onIdle != nil {
			m.onIdle(deviceID)
		}
	}
	for _, ref := range ownerReleases {
		if !m.claimOwnerRelease(ref) {
			continue
		}
		if m.onOwnerIdle != nil {
			m.onOwnerIdle(ref.DeviceID, ref.IdentityID)
		}
	}
}

// claimIdleRelease re-checks under the lock that the device is still idle.
func (m *PresenceManager) claimIdleRelease(deviceID string) bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	if device := m.devices[deviceID]; device != nil && len(device.sessions) > 0 {
		return false
	}
	delete(m.emptySince, deviceID)
	return true
}

// claimOwnerRelease re-checks that the identity did not rejoin before its
// cached port is closed.
func (m *PresenceManager) claimOwnerRelease(ref ownerRef) bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	delete(m.emptyOwners, ref)
	return !m.hasIdentitySessionsLocked(ref.DeviceID, ref.IdentityID)
}

var presenceManagerInstance = NewPresenceManager(func(deviceID string) {
	deviceManagerInstance.ReleaseDevice(deviceID)
})

func init() {
	presenceManagerInstance.onOwnerIdle = func(deviceID, identityID string) {
		deviceManagerInstance.ReleaseOwner(deviceID, identityID)
	}
	presenceManagerInstance.Start()
}
