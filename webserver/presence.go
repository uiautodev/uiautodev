package webserver

import (
	"context"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/gorilla/websocket"
	"github.com/labstack/echo/v4"

	"github.com/uiautodev/uiautodev/webserver/cluster"
)

// OccupancyState describes the caller's relationship to a device.
type OccupancyState string

const (
	OccupancyFree      OccupancyState = "free"
	OccupancyMine      OccupancyState = "mine"
	OccupancyShared    OccupancyState = "shared"
	OccupancyReadOnly  OccupancyState = "readonly"
	OccupancyBusy      OccupancyState = "busy"
	OccupancyPreempted OccupancyState = "preempted"
)

// OccupancyStateList lists every supported occupancy state.
var OccupancyStateList = []OccupancyState{
	OccupancyFree, OccupancyMine, OccupancyShared, OccupancyReadOnly, OccupancyBusy, OccupancyPreempted,
}

// Valid reports whether the state is one of the supported values.
func (s OccupancyState) Valid() bool {
	for _, state := range OccupancyStateList {
		if s == state {
			return true
		}
	}
	return false
}

// Occupant is one identity using a device, aggregated across its sessions.
type Occupant struct {
	ID   string `json:"id" example:"login:alice"`
	Name string `json:"name" example:"Alice"`
	// Nickname is set for anonymous browsers that chose a display name; the
	// web UI shows it exactly as the caller typed it.
	Nickname  string    `json:"nickname,omitempty" example:"Alice"`
	Email     string    `json:"email,omitempty" example:"alice@example.com"`
	AvatarURL string    `json:"avatar_url,omitempty" example:"https://avatars.githubusercontent.com/u/1"`
	Anonymous bool      `json:"anonymous"`
	Sessions  int       `json:"sessions"`
	LastSeen  time.Time `json:"last_seen"`
}

// Notice is attached to an occupancy after the caller was preempted.
type Notice struct {
	Reason string    `json:"reason" example:"taken over by another user"`
	By     Occupant  `json:"by"`
	At     time.Time `json:"at"`
}

// Occupancy is the occupancy snapshot of one device for one caller.
type Occupancy struct {
	DeviceID  string         `json:"device_id" example:"emulator-5554"`
	State     OccupancyState `json:"state"`
	InUse     bool           `json:"in_use"`
	Mine      bool           `json:"mine"`
	Since     *time.Time     `json:"since,omitempty"`
	Occupants []Occupant     `json:"occupants,omitempty"`
	Observers []Occupant     `json:"observers,omitempty"`
	Takeover  TakeoverPolicy `json:"takeover"`
	// Policy is the deprecated alias of Takeover kept for clients that still
	// read the pre-rename occupancy field. It mirrors Takeover and will be
	// removed after one release.
	Policy      TakeoverPolicy `json:"policy"`
	CanTakeover bool           `json:"can_takeover"`
	CanObserve  bool           `json:"can_observe"`
	Notice      *Notice        `json:"notice,omitempty"`
	// SessionID is the caller's device session on this device, when one exists.
	// Clients address the device with this ID on every later request and stream.
	SessionID string `json:"session_id,omitempty" example:"s-0123456789abcdef0123456789abcdef"`
	// Mode is the caller's session mode (control or readonly), omitted without a session.
	Mode DeviceAccessMode `json:"mode,omitempty"`
	// ExpiresAt is when the caller's own session is due to be reaped: the
	// later of its lease deadline and lastSeen + idle_timeout. It tells an
	// API client when a lease has to be renewed. Omitted when the caller has
	// no session on the device, or while that session has an open stream or
	// event subscription (the sweeper never reaps those, so the deadline would
	// be misleading).
	ExpiresAt *time.Time `json:"expires_at,omitempty"`
}

const sessionIDPrefix = "s-"

// newDeviceSessionID returns an unguessable device session ID. The s- prefix
// keeps session URLs distinct from device IDs (a-, i-, h-, d-, m- and r-).
func newDeviceSessionID() string {
	return sessionIDPrefix + newSessionID()
}

// SessionEndReason explains why a device session ended.
type SessionEndReason string

const (
	SessionEndStopped       SessionEndReason = "stopped"
	SessionEndReleased      SessionEndReason = "released"
	SessionEndPreempted     SessionEndReason = "preempted"
	SessionEndExpired       SessionEndReason = "expired"
	SessionEndDeviceOffline SessionEndReason = "device_offline"
	SessionEndTokenRevoked  SessionEndReason = "token_revoked"
	SessionEndDeviceReset   SessionEndReason = "device_reset"
)

// SessionEvent is one JSON message on /stream/sessions/:session_id.
type SessionEvent struct {
	Type      string           `json:"type"`
	SessionID string           `json:"session_id,omitempty"`
	DeviceID  string           `json:"device_id,omitempty"`
	Mode      DeviceAccessMode `json:"mode,omitempty"`
	Occupancy *Occupancy       `json:"occupancy,omitempty"`
	Code      string           `json:"code,omitempty"`
	Reason    SessionEndReason `json:"reason,omitempty"`
	By        *Occupant        `json:"by,omitempty"`
	Notice    *Notice          `json:"notice,omitempty"`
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
	subscribers map[int]func(SessionEvent)
	// legacyAliases are the cookie/token derived session IDs of the identity
	// that acquired this session. They keep older internal lookups working; the
	// explicit session ID remains the only public device handle.
	legacyAliases map[string]struct{}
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

// sessionEndedOccupancy builds the occupancy carried by a session ended
// response so clients can route or show the reason.
func (m *PresenceManager) sessionEndedOccupancy(record evictionRecord) Occupancy {
	occ := freeOccupancy(record.DeviceID)
	occ.Notice = &Notice{Reason: string(record.Reason), By: record.By, At: record.At}
	if record.Reason == SessionEndPreempted {
		occ.State = OccupancyPreempted
	}
	return occ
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

// ResolveSession validates an explicit session ID for a request. It returns
// the access mode when the session is live and owned by the caller, or a
// structured error for ended / forbidden / unknown sessions.
func (m *PresenceManager) ResolveSession(sessionID, deviceID, ownerID string) (DeviceAccessMode, *PresenceError) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if device, session := m.locateSessionLocked(sessionID); session != nil {
		if deviceID != "" && device != deviceID {
			return "", &PresenceError{Status: http.StatusForbidden, Code: "session_forbidden", Message: "session does not belong to this device", Occupancy: freeOccupancy(deviceID)}
		}
		if session.Identity.ID != ownerID {
			return "", &PresenceError{Status: http.StatusForbidden, Code: "session_forbidden", Message: "session belongs to another user", Occupancy: freeOccupancy(device)}
		}
		session.LastSeen = m.now()
		delete(m.subscriberGrace, sessionID)
		m.markPersist()
		return session.Mode, nil
	}
	if record, ok := m.evicted[sessionID]; ok {
		if deviceID != "" && record.DeviceID != deviceID {
			return "", &PresenceError{Status: http.StatusForbidden, Code: "session_forbidden", Message: "session does not belong to this device", Occupancy: freeOccupancy(deviceID)}
		}
		if record.OwnerID != "" && record.OwnerID != ownerID {
			return "", &PresenceError{Status: http.StatusForbidden, Code: "session_forbidden", Message: "session belongs to another user", Occupancy: freeOccupancy(record.DeviceID)}
		}
		occ := m.sessionEndedOccupancy(record)
		if record.Reason == SessionEndPreempted {
			return "", &PresenceError{Status: http.StatusConflict, Code: "preempted", Message: "device session was preempted", Occupancy: occ}
		}
		return "", &PresenceError{Status: http.StatusGone, Code: "session_ended", Message: string(record.Reason), Occupancy: occ}
	}
	return "", &PresenceError{Status: http.StatusNotFound, Code: "session_not_found", Message: "session not found", Occupancy: freeOccupancy(deviceID)}
}

// isAdminIdentity reports whether the caller is an API token with the admin
// role. Browser, proxy and anonymous identities are never admins because only
// API tokens carry a role.
func isAdminIdentity(identity *Identity) bool {
	return identity != nil && identity.TokenRole == TokenRoleAdmin
}

// isObserverIdentity reports whether the caller has the read-only observer
// role. Observer users and tokens may view a device but never control it,
// regardless of the takeover policy.
func isObserverIdentity(identity *Identity) bool {
	return identity != nil && identity.TokenRole == TokenRoleObserver
}

// canOccupyDevice reports whether the identity may hold a control session.
// Anonymous callers must pick a nickname first (the web UI gates them and the
// API rejects the acquire); unknown callers without a name cannot occupy
// devices. Read-only observation does not require a nickname so the read-only
// embed view keeps working.
func canOccupyDevice(identity *Identity) bool {
	if identity == nil {
		return false
	}
	return !identity.Anonymous || identity.Nickname != ""
}

// canTakeover reports whether the caller may take over a device in use. The
// takeover policy decides between no takeover, admin tokens only, or every
// identity.
func canTakeover(identity *Identity, cfg PresenceAccessConfig) bool {
	if identity == nil || isObserverIdentity(identity) || !canOccupyDevice(identity) {
		return false
	}
	switch cfg.Takeover {
	case TakeoverAll:
		return true
	case TakeoverAdmin:
		return isAdminIdentity(identity)
	default:
		return false
	}
}

// canAutoTakeover reports whether a control request may silently take over the
// current controller. Only admin tokens do that; other identities must send an
// explicit takeover request.
func canAutoTakeover(identity *Identity, cfg PresenceAccessConfig) bool {
	return isAdminIdentity(identity) && canTakeover(identity, cfg)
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
			subscribers: make(map[int]func(SessionEvent)),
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
// subscriber currently watching the session.
func notifySessionSubscribers(session *presenceSession, ev SessionEvent) []func() {
	if len(session.subscribers) == 0 {
		return nil
	}
	subs := make([]func(SessionEvent), 0, len(session.subscribers))
	for _, sub := range session.subscribers {
		subs = append(subs, sub)
	}
	return []func(){
		func() {
			for _, sub := range subs {
				sub(ev)
			}
		},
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
// port through onOwnerIdle instead of onIdle: the latter performs the slave's
// whole-device DELETE /connect, which would block on an unreachable slave and
// delay releasing the remaining devices.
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

// Occupancy returns the occupancy of a device for the given caller.
func (m *PresenceManager) Occupancy(deviceID string, identity *Identity, sessionID string) Occupancy {
	cfg := getAccessConfig().Presence
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.occupancyLocked(deviceID, identity, sessionID, cfg)
}

// Snapshot returns the occupancy of every tracked device for the caller.
func (m *PresenceManager) Snapshot(identity *Identity, sessionID string) map[string]Occupancy {
	cfg := getAccessConfig().Presence
	m.mu.Lock()
	defer m.mu.Unlock()
	out := make(map[string]Occupancy, len(m.devices))
	for deviceID := range m.devices {
		out[deviceID] = m.occupancyLocked(deviceID, identity, sessionID, cfg)
	}
	return out
}

func occupantFromSessions(identity Identity, sessions int, lastSeen time.Time) Occupant {
	return Occupant{
		ID:        identity.ID,
		Name:      identity.Name,
		Nickname:  identity.Nickname,
		Email:     identity.Email,
		AvatarURL: resolveAvatarURL(identity.ID, identity.AvatarURL),
		Anonymous: identity.Anonymous,
		Sessions:  sessions,
		LastSeen:  lastSeen,
	}
}

// occupancyLocked computes the snapshot. Caller must hold m.mu.
func (m *PresenceManager) occupancyLocked(
	deviceID string,
	self *Identity,
	sessionID string,
	cfg PresenceAccessConfig,
) Occupancy {
	occ := Occupancy{
		DeviceID:   deviceID,
		State:      OccupancyFree,
		Takeover:   cfg.Takeover,
		Policy:     cfg.Takeover,
		CanObserve: cfg.AllowObservers,
	}
	device := m.devices[deviceID]
	if device == nil || len(device.sessions) == 0 {
		return occ
	}

	controlByID := make(map[string][]*presenceSession)
	readOnlyByID := make(map[string][]*presenceSession)
	var earliest *time.Time
	for _, session := range device.sessions {
		if session.Mode == AccessModeControl {
			controlByID[session.Identity.ID] = append(controlByID[session.Identity.ID], session)
			started := session.StartedAt
			if earliest == nil || started.Before(*earliest) {
				earliest = &started
			}
		} else {
			readOnlyByID[session.Identity.ID] = append(readOnlyByID[session.Identity.ID], session)
		}
	}

	occ.Occupants = occupantsFrom(controlByID)
	occ.Observers = occupantsFrom(readOnlyByID)
	occ.InUse = len(occ.Occupants) > 0
	occ.Since = earliest

	selfID := ""
	if self != nil {
		selfID = self.ID
	}
	myControl := controlByID[selfID]
	myReadOnly := readOnlyByID[selfID]
	mySession := m.sessionByIdentityLocked(deviceID, selfID)
	if mySession != nil {
		occ.SessionID = mySession.SessionID
		occ.Mode = mySession.Mode
	}

	switch {
	case len(myControl) > 0:
		occ.Mine = true
		if len(myControl) > 1 {
			occ.State = OccupancyShared
		} else {
			occ.State = OccupancyMine
		}
	case len(myReadOnly) > 0:
		occ.State = OccupancyReadOnly
	case occ.InUse:
		occ.State = OccupancyBusy
	}

	if occ.InUse && !occ.Mine && canTakeover(self, cfg) {
		occ.CanTakeover = true
	}
	if record, ok := m.evicted[sessionID]; ok && record.DeviceID == deviceID && record.Reason == SessionEndPreempted {
		occ.State = OccupancyPreempted
		occ.Notice = &Notice{Reason: string(record.Reason), By: record.By, At: record.At}
	}
	// The caller's own deadline is max(leaseUntil, lastSeen + idle): it is
	// what the sweeper enforces and what a leased client must renew before.
	// An open stream or event subscription exempts the session from reaping
	// regardless of this deadline, so reporting one would be a lie; omit it
	// while attached.
	if mySession != nil && mySession.streams == 0 && len(mySession.subscribers) == 0 {
		expires := mySession.LastSeen.Add(cfg.IdleTimeout.Duration())
		if mySession.LeaseUntil.After(expires) {
			expires = mySession.LeaseUntil
		}
		occ.ExpiresAt = &expires
	}
	return occ
}

func occupantsFrom(groups map[string][]*presenceSession) []Occupant {
	out := make([]Occupant, 0, len(groups))
	for _, sessions := range groups {
		lastSeen := sessions[0].LastSeen
		for _, session := range sessions[1:] {
			if session.LastSeen.After(lastSeen) {
				lastSeen = session.LastSeen
			}
		}
		out = append(out, occupantFromSessions(sessions[0].Identity, len(sessions), lastSeen))
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].LastSeen.Equal(out[j].LastSeen) {
			return out[i].ID < out[j].ID
		}
		return out[i].LastSeen.After(out[j].LastSeen)
	})
	return out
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

// presenceSessionRef identifies the session a request acts on.
type presenceSessionRef struct {
	DeviceID  string
	SessionID string
}

type presenceContextKey struct{}

// streamOwner identifies the identity behind a stream connection so streams
// opened while presence is disabled can still be revoked on role/token changes.
type streamOwner struct {
	IdentityID string
	Source     AuthSource
}

type streamOwnerContextKey struct{}

// presenceSessionFromContext returns the session a stream request holds.
func presenceSessionFromContext(ctx context.Context) *presenceSessionRef {
	ref, _ := ctx.Value(presenceContextKey{}).(*presenceSessionRef)
	return ref
}

// RegisterStreamConn registers a websocket connection with the request's
// presence session so preemption and idle release can close it. It returns an
// unregister function (nil when the request has no session).
//
// While the stream is attached the session is exempt from idle reaping: a
// screen stream that keeps rendering is activity even though it carries no HTTP
// requests.
func (m *PresenceManager) RegisterStreamConn(ctx context.Context, conn *websocket.Conn) func() {
	kick := func(reason string) {
		_ = conn.WriteControl(
			websocket.CloseMessage,
			websocket.FormatCloseMessage(4001, reason),
			time.Now().Add(2*time.Second),
		)
		_ = conn.Close()
	}
	if ref := presenceSessionFromContext(ctx); ref != nil {
		return m.attachStream(ref, kick)
	}
	owner, ok := ctx.Value(streamOwnerContextKey{}).(streamOwner)
	if !ok || owner.IdentityID == "" {
		return nil
	}
	return m.attachIdentityStream(owner, kick)
}

// attachIdentityStream registers a stream connection that has no presence
// session (presence disabled) under its owning identity.
func (m *PresenceManager) attachIdentityStream(owner streamOwner, kick func(string)) func() {
	m.mu.Lock()
	if m.identityStreams == nil {
		m.identityStreams = make(map[streamOwner]map[int]func(string))
	}
	streams := m.identityStreams[owner]
	if streams == nil {
		streams = make(map[int]func(string))
		m.identityStreams[owner] = streams
	}
	m.nextKickID++
	id := m.nextKickID
	streams[id] = kick
	m.mu.Unlock()

	var once sync.Once
	return func() {
		once.Do(func() {
			m.mu.Lock()
			defer m.mu.Unlock()
			if current := m.identityStreams[owner]; current != nil {
				delete(current, id)
				if len(current) == 0 {
					delete(m.identityStreams, owner)
				}
			}
		})
	}
}

// attachStream registers the kick callback of one stream connection and marks
// the session as streaming. It returns an unregister function (nil when the
// session no longer exists).
func (m *PresenceManager) attachStream(ref *presenceSessionRef, kick func(string)) func() {
	m.mu.Lock()
	session := m.sessionLocked(ref.DeviceID, ref.SessionID)
	if session == nil {
		m.mu.Unlock()
		return nil
	}
	if session.kicks == nil {
		session.kicks = make(map[int]func(string))
	}
	m.nextKickID++
	id := m.nextKickID
	session.kicks[id] = kick
	session.streams++
	session.LastSeen = m.now()
	m.mu.Unlock()
	m.markPersist()

	var once sync.Once
	return func() {
		once.Do(func() {
			m.mu.Lock()
			defer m.mu.Unlock()
			if session := m.sessionLocked(ref.DeviceID, ref.SessionID); session != nil {
				delete(session.kicks, id)
				if session.streams > 0 {
					session.streams--
				}
				session.LastSeen = m.now()
				m.markPersist()
			}
		})
	}
}

// RegisterStreamConn is the package-level hook installed on the device package.
func RegisterStreamConn(ctx context.Context, conn *websocket.Conn) func() {
	return presenceManagerInstance.RegisterStreamConn(ctx, conn)
}

// RegisterProxiedStreamConn ties a connection the master forwards to a slave to
// the request's presence session. A proxied websocket never reaches the device
// stream hook on either side, so closing the tunnel connection is what ends the
// stream when the session is preempted or released.
func RegisterProxiedStreamConn(ctx context.Context, conn net.Conn) func() {
	ref := presenceSessionFromContext(ctx)
	if ref == nil {
		return nil
	}
	return presenceManagerInstance.attachStream(ref, func(string) {
		_ = conn.Close()
	})
}

// StreamReadOnly reports whether the stream request belongs to a read-only
// session. The scrcpy and screen-frames websockets are bidirectional, so the
// device layer must drop input messages from observers instead of relying on the
// frontend to disable controls.
func StreamReadOnly(ctx context.Context) bool {
	if cluster.PresenceReadOnly(ctx) {
		return true
	}
	ref := presenceSessionFromContext(ctx)
	if ref == nil {
		return false
	}
	mode, ok := presenceManagerInstance.Mode(ref.DeviceID, ref.SessionID)
	return ok && mode == AccessModeReadOnly
}

// isDeviceFileWrite reports whether the method/path is a device file write
// (PUT/DELETE under /files or PUT /directories). GET file listing/download is
// read-only.
func isDeviceFileWrite(method, path string) bool {
	if method == http.MethodGet || method == http.MethodHead || method == http.MethodOptions {
		return false
	}
	const prefix = "/api/v1/devices/"
	if !strings.HasPrefix(path, prefix) {
		return false
	}
	_, subpath, ok := strings.Cut(strings.TrimPrefix(path, prefix), "/")
	if !ok {
		return false
	}
	return subpath == "files" || strings.HasPrefix(subpath, "files/") ||
		subpath == "directories" || strings.HasPrefix(subpath, "directories/")
}

// isControlRequest reports whether the request mutates or controls a device.
func isControlRequest(c echo.Context) bool {
	method := c.Request().Method
	path := c.Request().URL.Path
	if method == http.MethodGet || method == http.MethodHead {
		return strings.HasSuffix(path, "/connect")
	}
	if method == http.MethodOptions {
		return false
	}
	switch {
	case strings.HasPrefix(path, "/proxy/devices/"):
		return true
	case strings.Contains(path, "/actions/"):
		return true
	case strings.HasSuffix(path, "/shell"):
		return true
	case strings.HasSuffix(path, "/connect"):
		return true
	case strings.HasSuffix(path, "/clipboard"), strings.HasSuffix(path, "/location"), strings.HasSuffix(path, "/settings"):
		return true
	case strings.HasSuffix(path, "/start"), strings.HasSuffix(path, "/stop"):
		return true
	case method == http.MethodDelete && strings.Contains(path, "/apps/"):
		// Uninstalling an app mutates the device.
		return true
	case method == http.MethodPost && strings.HasSuffix(path, "/apps"):
		// Installing a package changes the device, while GET .../apps only
		// lists packages and stays readable for observers.
		return true
	case isDeviceFileWrite(method, path):
		// File and directory writes mutate the device; GET file listing and
		// download remain readable.
		return true
	}
	return false
}

// isPresenceEndpoint reports whether the path is served by the presence API
// itself and must bypass the presence middleware.
func isPresenceEndpoint(c echo.Context) bool {
	return strings.HasSuffix(c.Request().URL.Path, "/presence")
}

// tokenRoleAllowsControl reports whether an API token may drive a device. Only
// admin and user tokens qualify; observer tokens stay on the local read-only
// path so the peer mode header can never upgrade them to control.
func tokenRoleAllowsControl(role TokenRole) bool {
	return role == TokenRoleAdmin || role == TokenRoleUser
}

// isClusterPeerRequest reports whether an upstream master forwarded the
// request and already enforced device presence for its own users. The slave
// must not apply a second check: it sees only the master's transport (no caller
// cookie) and would treat every master user as a different, read-only identity.
//
// Push traffic is authenticated by the tunnel marker. Direct traffic must use
// a named API token created on the slave plus the occupancy mode header the
// master adds. Persisted user tokens belong to login users (who can read them
// from /api/v1/me), so anonymous, login, user-token and observer-token requests
// carrying the same header are not trusted.
func isClusterPeerRequest(c echo.Context) bool {
	if cluster.IsTunnelRequest(c.Request().Context()) {
		return true
	}
	identity, ok := identityFrom(c)
	if !ok || identity.Source != AuthSourceToken || identity.UserToken != "" || !tokenRoleAllowsControl(identity.TokenRole) {
		return false
	}
	return cluster.ValidPresenceMode(c.Request().Header.Get(cluster.PresenceModeHeader))
}

// isDeviceInfoRequest reports a plain GET of one device's metadata, used by
// the device list to fetch model/product in the background. Match the route
// pattern rather than the decoded path so percent-encoded IDs stay passive.
func isDeviceInfoRequest(c echo.Context) bool {
	return c.Request().Method == http.MethodGet && c.Path() == "/api/v1/devices/:device_id"
}

func isMetaRequest(c echo.Context) bool {
	return strings.HasSuffix(c.Request().URL.Path, "/meta")
}

// isPassiveRequest reports device requests that must not claim a device by
// themselves, such as editing metadata or reading device info from the device
// list. They still refresh an existing session.
func isPassiveRequest(c echo.Context) bool {
	return isMetaRequest(c) || isDeviceInfoRequest(c)
}

func writePresenceError(c echo.Context, err *PresenceError) error {
	return c.JSONPretty(err.Status, APIResponse{
		Code:    err.Status,
		Message: err.Code,
		Data:    err.Occupancy,
	}, "  ")
}

// presenceMiddleware auto-creates sessions for device requests, refreshes their
// last-seen time and enforces the read-only/observer rules.
func sessionExemptRequest(c echo.Context) bool {
	path := c.Request().URL.Path
	method := c.Request().Method
	if method == http.MethodGet && c.Path() == "/api/v1/devices/:device_id" {
		return true
	}
	if strings.HasSuffix(path, "/meta") {
		return true
	}
	if method == http.MethodDelete && c.Path() == "/api/v1/devices/:device_id/connect" {
		return true
	}
	return false
}

func sessionMiddleware() echo.MiddlewareFunc {
	return func(next echo.HandlerFunc) echo.HandlerFunc {
		return func(c echo.Context) error {
			deviceID := c.Param("device_id")
			if deviceID == "" || isPresenceEndpoint(c) {
				return next(c)
			}
			if c.Request().Method == http.MethodOptions {
				return next(c)
			}
			if isClusterPeerRequest(c) {
				if cluster.ProxiedReadOnly(c.Request()) {
					if isControlRequest(c) {
						return writePresenceError(c, &PresenceError{
							Status:    http.StatusForbidden,
							Code:      "readonly",
							Message:   "read-only session cannot control the device",
							Occupancy: freeOccupancy(deviceID),
						})
					}
					ctx := cluster.WithPresenceReadOnly(c.Request().Context(), true)
					c.SetRequest(c.Request().WithContext(ctx))
				}
				return next(c)
			}
			identity, ok := identityFrom(c)
			if ok {
				ctx := context.WithValue(c.Request().Context(), streamOwnerContextKey{}, streamOwner{
					IdentityID: identity.ID,
					Source:     identity.Source,
				})
				c.SetRequest(c.Request().WithContext(ctx))
			}
			pathSessionID := sessionPathSessionID(c)
			if sessionExemptRequest(c) && pathSessionID == "" {
				if ok && isDeviceInfoRequest(c) && getAccessConfig().Presence.Enabled {
					if perr := checkPresenceDevice(newDeviceInventory(), deviceID); perr != nil {
						return writePresenceError(c, perr)
					}
				}
				return next(c)
			}
			if !ok {
				return writePresenceError(c, &PresenceError{Status: http.StatusUnauthorized, Code: "identity_required", Message: "identity required", Occupancy: freeOccupancy(deviceID)})
			}
			sessionID := pathSessionID
			if sessionID == "" {
				return writePresenceError(c, &PresenceError{
					Status:    http.StatusBadRequest,
					Code:      "session_required",
					Message:   "use the device session path /api/v1/devices/s-<session_id>/...",
					Occupancy: freeOccupancy(deviceID),
				})
			}
			if pathSessionID != "" {
				deviceID = sessionPathDeviceID(c, "")
			}
			mode, perr := presenceManagerInstance.ResolveSession(sessionID, deviceID, identity.ID)
			if perr != nil {
				return writePresenceError(c, perr)
			}
			if (mode == AccessModeReadOnly || isObserverIdentity(&identity.Identity)) && isControlRequest(c) {
				occ := presenceManagerInstance.Occupancy(deviceID, &identity.Identity, sessionID)
				return writePresenceError(c, &PresenceError{
					Status:    http.StatusForbidden,
					Code:      "readonly",
					Message:   "read-only session cannot control the device",
					Occupancy: occ,
				})
			}
			ref := &presenceSessionRef{DeviceID: deviceID, SessionID: sessionID}
			c.Set(presenceCtxKey, ref)
			ctx := context.WithValue(c.Request().Context(), presenceContextKey{}, ref)
			ctx = cluster.WithPresenceReadOnly(ctx, mode == AccessModeReadOnly)
			c.SetRequest(c.Request().WithContext(ctx))
			return next(c)
		}
	}
}

// presencePutRequest is the body of the single-device presence endpoint.
type presencePutRequest struct {
	Mode     DeviceAccessMode `json:"mode,omitempty"`
	Takeover bool             `json:"takeover,omitempty"`
	// TTL is an optional Go duration string ("2h", "30m") requesting an
	// explicit lease on the device. Empty keeps the session's current lease;
	// a fresh API token/MCP control session without a lease gets the default
	// 12h lease, while browser/anonymous/read-only callers stay on idle_timeout.
	TTL string `json:"ttl,omitempty" example:"30m"`
}

// maxLeaseTTL bounds an explicit ttl lease. Without a cap an identity allowed
// to control a device (anonymous included) could pin it forever when takeover
// is disabled, and a crashed CI process would never lose the device to the
// idle sweeper. A day is long enough for real jobs; longer needs a manual
// release or a new acquire after the lease ends.
const defaultLeaseTTL = 12 * time.Hour

func defaultLeaseFor(identity *requestIdentity, mode DeviceAccessMode) time.Duration {
	if identity == nil || mode != AccessModeControl {
		return 0
	}
	switch identity.Source {
	case AuthSourceToken, AuthSourceMCP:
		return defaultLeaseTTL
	default:
		return 0
	}
}

const maxLeaseTTL = 24 * time.Hour

// parseLeaseTTL validates the ttl field of a presence request: empty means
// "keep the current lease", any other value must parse as a positive Go
// duration no longer than maxLeaseTTL.
func parseLeaseTTL(raw string) (time.Duration, error) {
	if raw == "" {
		return 0, nil
	}
	ttl, err := time.ParseDuration(raw)
	if err != nil {
		return 0, err
	}
	if ttl <= 0 {
		return 0, fmt.Errorf("ttl must be a positive duration")
	}
	if ttl > maxLeaseTTL {
		return 0, fmt.Errorf("ttl must not exceed %s", maxLeaseTTL)
	}
	return ttl, nil
}

// presenceBatchRequest is the body of the batch presence endpoint.
type presenceBatchRequest struct {
	Devices map[string]presencePutRequest `json:"devices" example:"{\"emulator-5554\":{\"ttl\":\"30m\"}}"`
}

// presenceEnabled reports whether this process tracks device occupancy. The
// desktop app is a trusted single-user client and always runs without it.
func presenceEnabled() bool {
	return getAccessConfig().Presence.Enabled
}

// Acquires or renews the caller's presence session on a device. A device that
// does not currently exist is rejected with 404 and an inventory failure with
// 503; renewing an existing session still succeeds so a heartbeat survives a
// temporary inventory failure.
//
// Request: JSON {mode?: `control`|`observe`, takeover?: boolean, ttl?: duration string (default 12h for API token/MCP control)}
// Response: APIResponse{data: Occupancy}
func presencePutHandler(c echo.Context) error {
	deviceID := c.Param("device_id")
	identity, ok := identityFrom(c)
	if !ok {
		return c.JSONPretty(http.StatusInternalServerError, APIResponse{Code: 500, Message: "identity unavailable"}, "  ")
	}
	var req presencePutRequest
	if err := c.Bind(&req); err != nil {
		return c.JSONPretty(http.StatusBadRequest, APIResponse{Code: 400, Message: "invalid request body: " + err.Error()}, "  ")
	}
	if req.Mode != "" && !req.Mode.Valid() {
		return c.JSONPretty(http.StatusBadRequest, APIResponse{Code: 400, Message: "invalid mode"}, "  ")
	}
	ttl, err := parseLeaseTTL(req.TTL)
	if err != nil {
		return c.JSONPretty(http.StatusBadRequest, APIResponse{Code: 400, Message: "invalid ttl: " + err.Error()}, "  ")
	}
	sessionID := sessionPathSessionID(c)
	mode := req.Mode
	if sessionID != "" {
		if mode == "" {
			existingMode, perr := presenceManagerInstance.ResolveSession(sessionID, deviceID, identity.ID)
			if perr != nil {
				return writePresenceError(c, perr)
			}
			mode = existingMode
		} else if _, perr := presenceManagerInstance.ResolveSession(sessionID, deviceID, identity.ID); perr != nil {
			return writePresenceError(c, perr)
		}
	}
	if mode == "" {
		mode = AccessModeControl
	}
	if getAccessConfig().Presence.Enabled {
		if mode == AccessModeControl && !canOccupyDevice(&identity.Identity) {
			return c.JSONPretty(http.StatusForbidden, APIResponse{Code: http.StatusForbidden, Message: "nickname required to occupy devices"}, "  ")
		}
		if clusterDeviceUnavailable(deviceID) {
			if presenceManagerInstance.HasDeviceSessions(deviceID) {
				presenceManagerInstance.ReleaseOfflineDevice(deviceID)
			}
			return c.JSONPretty(http.StatusNotFound, APIResponse{Code: 404, Message: "device_not_found"}, "  ")
		}
		if !presenceManagerInstance.HasSessions(deviceID, identity.ID) {
			if perr := checkPresenceDevice(newDeviceInventory(), deviceID); perr != nil {
				if perr.Status == http.StatusServiceUnavailable {
					slog.Warn("presence device inventory unavailable", "device_id", deviceID, "error", perr.Message)
					return c.JSONPretty(http.StatusServiceUnavailable, APIResponse{Code: 503, Message: perr.Code}, "  ")
				}
				return c.JSONPretty(http.StatusNotFound, APIResponse{Code: 404, Message: perr.Code}, "  ")
			}
		}
	}
	occ, perr := presenceManagerInstance.acquireWithDefault(deviceID, *identity, mode, req.Takeover, clientIP(c), c.Request().UserAgent(), ttl, defaultLeaseFor(identity, mode))
	if perr != nil {
		return writePresenceError(c, perr)
	}
	return c.JSONPretty(http.StatusOK, APIResponse{Code: 0, Message: "ok", Data: occ}, "  ")
}

// Releases the caller's presence session on a device.
//
// Request: none
// Response: APIResponse{code, message}
func presenceDeleteHandler(c echo.Context) error {
	deviceID := c.Param("device_id")
	identity, ok := identityFrom(c)
	if !ok {
		return c.JSONPretty(http.StatusInternalServerError, APIResponse{Code: 500, Message: "identity unavailable"}, "  ")
	}
	sessionID := sessionPathSessionID(c)
	if sessionID != "" {
		if _, perr := presenceManagerInstance.ResolveSession(sessionID, deviceID, identity.ID); perr != nil {
			if perr.Status == http.StatusForbidden {
				return writePresenceError(c, perr)
			}
			return c.JSONPretty(http.StatusOK, APIResponse{Code: 0, Message: "ok"}, "  ")
		}
		presenceManagerInstance.Release(deviceID, sessionID)
		return c.JSONPretty(http.StatusOK, APIResponse{Code: 0, Message: "ok"}, "  ")
	}
	presenceManagerInstance.ReleaseByIdentity(deviceID, identity.ID)
	return c.JSONPretty(http.StatusOK, APIResponse{Code: 0, Message: "ok"}, "  ")
}

// Returns the occupancy snapshot visible to the caller.
//
// Request: none
// Response: APIResponse{data: {devices: {<device_id>: Occupancy} = {"emulator-5554": {"device_id": "emulator-5554", "state": "free", "takeover": "none"}}}}
func presenceSnapshotHandler(c echo.Context) error {
	identity, ok := identityFrom(c)
	if !ok {
		return c.JSONPretty(http.StatusInternalServerError, APIResponse{Code: 500, Message: "identity unavailable"}, "  ")
	}
	devices := map[string]Occupancy{}
	if presenceEnabled() {
		devices = presenceManagerInstance.Snapshot(&identity.Identity, "")
	}
	// Occupancy of hidden devices would leak their IDs, so drop them here even
	// though the API that acquires them already rejects the request.
	filter := deviceAccessFrom(c)
	for deviceID := range devices {
		if !filter.Allowed(deviceID) {
			delete(devices, deviceID)
		}
	}
	return c.JSONPretty(http.StatusOK, APIResponse{
		Code:    0,
		Message: "ok",
		Data:    map[string]any{"devices": devices},
	}, "  ")
}

// Acquires or renews presence for several devices in one call. Unknown devices
// reject the whole request with 404 and an inventory failure with 503 before
// any session is acquired.
//
// Request: JSON {devices: {<device_id>: {mode?, takeover?, ttl? (default 12h for API token/MCP control)}}}
// Response: APIResponse{data: {devices: {<device_id>: Occupancy} = {"emulator-5554": {"device_id": "emulator-5554", "state": "free", "takeover": "none"}}}}
func presenceBatchPutHandler(c echo.Context) error {
	identity, ok := identityFrom(c)
	if !ok {
		return c.JSONPretty(http.StatusInternalServerError, APIResponse{Code: 500, Message: "identity unavailable"}, "  ")
	}
	var req presenceBatchRequest
	if err := c.Bind(&req); err != nil {
		return c.JSONPretty(http.StatusBadRequest, APIResponse{Code: 400, Message: "invalid request body: " + err.Error()}, "  ")
	}
	filter := deviceAccessFrom(c)
	// Validate every entry before acquiring anything: a rejected request must
	// not leave the devices iterated before the bad entry acquired. Map
	// iteration order would otherwise decide which devices stay occupied.
	type batchEntry struct {
		deviceID string
		mode     DeviceAccessMode
		takeover bool
		ttl      time.Duration
	}
	entries := make([]batchEntry, 0, len(req.Devices))
	for deviceID, entry := range req.Devices {
		if !filter.Allowed(deviceID) {
			continue
		}
		mode := entry.Mode
		if mode == "" {
			mode = AccessModeControl
		}
		if !mode.Valid() {
			return c.JSONPretty(http.StatusBadRequest, APIResponse{Code: 400, Message: "invalid mode for " + deviceID}, "  ")
		}
		ttl, err := parseLeaseTTL(entry.TTL)
		if err != nil {
			return c.JSONPretty(http.StatusBadRequest, APIResponse{Code: 400, Message: "invalid ttl for " + deviceID + ": " + err.Error()}, "  ")
		}
		entries = append(entries, batchEntry{deviceID: deviceID, mode: mode, takeover: entry.Takeover, ttl: ttl})
	}
	if presenceEnabled() {
		if !canOccupyDevice(&identity.Identity) {
			for _, entry := range entries {
				if entry.mode == AccessModeControl {
					return c.JSONPretty(http.StatusForbidden, APIResponse{
						Code:    http.StatusForbidden,
						Message: "nickname required to occupy devices",
					}, "  ")
				}
			}
		}
		// Resolve every new device before acquiring anything for the same reason:
		// one unknown ID must not leave the devices iterated before it occupied.
		inventory := newDeviceInventory()
		for _, entry := range entries {
			if clusterDeviceUnavailable(entry.deviceID) {
				if presenceManagerInstance.HasDeviceSessions(entry.deviceID) {
					presenceManagerInstance.ReleaseOfflineDevice(entry.deviceID)
				}
				return c.JSONPretty(http.StatusNotFound, APIResponse{Code: 404, Message: "device_not_found"}, "  ")
			}
			if presenceManagerInstance.HasSessions(entry.deviceID, identity.ID) {
				continue
			}
			if perr := checkPresenceDevice(inventory, entry.deviceID); perr != nil {
				if perr.Status == http.StatusServiceUnavailable {
					slog.Warn("presence device inventory unavailable", "device_id", entry.deviceID, "error", perr.Message)
					return c.JSONPretty(http.StatusServiceUnavailable, APIResponse{Code: 503, Message: perr.Code}, "  ")
				}
				return c.JSONPretty(http.StatusNotFound, APIResponse{Code: 404, Message: perr.Code}, "  ")
			}
		}
	}
	result := make(map[string]Occupancy, len(entries))
	for _, entry := range entries {
		occ, perr := presenceManagerInstance.acquireWithDefault(entry.deviceID, *identity, entry.mode, entry.takeover, clientIP(c), c.Request().UserAgent(), entry.ttl, defaultLeaseFor(identity, entry.mode))
		if perr != nil {
			result[entry.deviceID] = perr.Occupancy
			continue
		}
		result[entry.deviceID] = occ
	}
	return c.JSONPretty(http.StatusOK, APIResponse{
		Code:    0,
		Message: "ok",
		Data:    map[string]any{"devices": result},
	}, "  ")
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
