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
	// ExpiresAt is when the caller's own session is due to be reaped: the
	// later of its lease deadline and lastSeen + idle_timeout. It tells an
	// API client when a lease has to be renewed. Omitted when the caller has
	// no session on the device, or while that session has an open stream
	// (the sweeper never reaps a streaming session, so the deadline would be
	// misleading).
	ExpiresAt *time.Time `json:"expires_at,omitempty"`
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
	Reason   string
	By       Occupant
	At       time.Time
}

// PresenceManager tracks device sessions in memory. Occupancy is not
// persisted: restarting the process clears it.
type PresenceManager struct {
	mu         sync.Mutex
	devices    map[string]*devicePresence
	emptySince map[string]time.Time
	// emptyOwners tracks identities that left a device while other identities
	// still hold sessions there, so only their forwarded port is released.
	emptyOwners map[ownerRef]time.Time
	evicted     map[string]evictionRecord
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
}

// NewPresenceManager creates an empty manager. onIdle is invoked (outside the
// lock) when a device becomes idle and its resource should be released.
func NewPresenceManager(onIdle func(deviceID string)) *PresenceManager {
	return &PresenceManager{
		devices:         make(map[string]*devicePresence),
		emptySince:      make(map[string]time.Time),
		emptyOwners:     make(map[ownerRef]time.Time),
		evicted:         make(map[string]evictionRecord),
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

// Close stops the background sweeper.
func (m *PresenceManager) Close() {
	select {
	case <-m.stop:
	default:
		close(m.stop)
	}
}

func (m *PresenceManager) sessionLocked(deviceID, sessionID string) *presenceSession {
	if device := m.devices[deviceID]; device != nil {
		return device.sessions[sessionID]
	}
	return nil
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
	return &Notice{Reason: record.Reason, By: occ, At: record.At}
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

// acquireWithDefault is acquire with a fallback lease defaultTTL used when the
// caller omitted ttl and the session has never had a lease (new session or
// LeaseUntil zero). An existing lease - active or already expired - is kept
// unchanged, so a heartbeat neither extends nor clears a lease the caller asked
// for earlier and an expired lease falls back to the idle_timeout rule.
// Internal acquires pass defaultTTL=0 to keep the plain idle_timeout behavior.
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
	var ownerReleases []ownerRef

	m.mu.Lock()
	if !cfg.Enabled {
		occ := Occupancy{
			DeviceID:   deviceID,
			State:      OccupancyFree,
			Takeover:   cfg.Takeover,
			Policy:     cfg.Takeover,
			CanObserve: cfg.AllowObservers,
		}
		m.mu.Unlock()
		return occ, nil
	}

	if mode == AccessModeControl && isObserverIdentity(&identity.Identity) {
		occ := m.occupancyLocked(deviceID, &identity.Identity, identity.SessionID, cfg)
		m.mu.Unlock()
		return occ, &PresenceError{
			Status:    http.StatusForbidden,
			Code:      "readonly",
			Message:   "observer role is read-only",
			Occupancy: occ,
		}
	}

	if mode == AccessModeControl && !canOccupyDevice(&identity.Identity) {
		occ := m.occupancyLocked(deviceID, &identity.Identity, identity.SessionID, cfg)
		m.mu.Unlock()
		return occ, &PresenceError{
			Status:    http.StatusForbidden,
			Code:      "nickname_required",
			Message:   "nickname required to occupy devices",
			Occupancy: occ,
		}
	}

	device := m.devices[deviceID]
	controllers := make([]*presenceSession, 0)
	if device != nil {
		controllers = make([]*presenceSession, 0, len(device.sessions))
		for _, session := range device.sessions {
			if session.Mode == AccessModeControl {
				controllers = append(controllers, session)
			}
		}
	}

	if mode == AccessModeReadOnly && !cfg.AllowObservers {
		occ := m.occupancyLocked(deviceID, &identity.Identity, identity.SessionID, cfg)
		m.mu.Unlock()
		return occ, &PresenceError{Status: http.StatusLocked, Code: "device_busy", Message: "observers are disabled", Occupancy: occ}
	}

	if mode == AccessModeControl {
		others := make([]*presenceSession, 0, len(controllers))
		for _, session := range controllers {
			if session.SessionID == identity.SessionID || session.Identity.ID == identity.ID {
				continue
			}
			others = append(others, session)
		}
		if len(others) > 0 {
			if !takeover || !canTakeover(&identity.Identity, cfg) {
				occ := m.occupancyLocked(deviceID, &identity.Identity, identity.SessionID, cfg)
				m.mu.Unlock()
				return occ, &PresenceError{Status: http.StatusLocked, Code: "device_busy", Message: "device is controlled by another user", Occupancy: occ}
			}
			by := occupantFromSessions(identity.Identity, 1, now)
			evictedIdentities := make(map[string]struct{})
			for _, session := range others {
				delete(device.sessions, session.SessionID)
				evictedIdentities[session.Identity.ID] = struct{}{}
				m.evicted[session.SessionID] = evictionRecord{
					DeviceID: deviceID,
					Reason:   "preempted",
					By:       by,
					At:       now,
				}
				for _, kick := range session.kicks {
					kicks = append(kicks, kick)
				}
			}
			// The preempted identity lost its device access immediately, so its
			// forwarding port must close right away instead of waiting for the
			// grace period that only protects browser reloads.
			for identityID := range evictedIdentities {
				if m.hasIdentitySessionsLocked(deviceID, identityID) {
					continue
				}
				ownerReleases = append(ownerReleases, ownerRef{DeviceID: deviceID, IdentityID: identityID})
			}
		}
	}

	if device == nil {
		device = &devicePresence{sessions: make(map[string]*presenceSession)}
		m.devices[deviceID] = device
	}

	existing := device.sessions[identity.SessionID]
	if existing == nil {
		session := &presenceSession{
			SessionID: identity.SessionID,
			Identity:  identity.Identity,
			Source:    identity.Source,
			Mode:      mode,
			StartedAt: now,
			LastSeen:  now,
			Remote:    remote,
			UA:        ua,
			kicks:     make(map[int]func(string)),
		}
		effectiveTTL := ttl
		if effectiveTTL <= 0 {
			effectiveTTL = defaultTTL
		}
		if effectiveTTL > 0 {
			session.LeaseUntil = now.Add(effectiveTTL)
		}
		device.sessions[identity.SessionID] = session
	} else {
		existing.Mode = mode
		existing.LastSeen = now
		existing.Identity = identity.Identity
		existing.Source = identity.Source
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
	delete(m.evicted, identity.SessionID)
	delete(m.emptySince, deviceID)
	// Any new session means the identity is still using the device, so the
	// cached port should survive until that session ends.
	delete(m.emptyOwners, ownerRef{DeviceID: deviceID, IdentityID: identity.ID})

	occ := m.occupancyLocked(deviceID, &identity.Identity, identity.SessionID, cfg)
	m.mu.Unlock()

	for _, kick := range kicks {
		kick("device taken over by " + identity.Name)
	}
	for _, ref := range ownerReleases {
		if !m.claimOwnerRelease(ref) {
			continue
		}
		if m.onOwnerIdle != nil {
			m.onOwnerIdle(ref.DeviceID, ref.IdentityID)
		}
	}
	return occ, nil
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
	now := m.now()
	var kicks []func(string)
	m.mu.Lock()
	device := m.devices[deviceID]
	if device == nil {
		m.mu.Unlock()
		return
	}
	session, ok := device.sessions[sessionID]
	if !ok {
		m.mu.Unlock()
		return
	}
	for _, kick := range session.kicks {
		kicks = append(kicks, kick)
	}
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

	// Without closing the streams a released session keeps its screen and input
	// connection alive; the device is then handed to the next user while the
	// previous one can still operate it.
	for _, kick := range kicks {
		kick("device session released")
	}
}

// ApplyUserRoleChange updates the identity snapshot stored in existing
// presence sessions when a user's or token's role changes. Downgrading to
// observer turns control sessions into read-only observers immediately and
// closes their open streams so an already connected client cannot keep sending
// input with the old permissions.
func (m *PresenceManager) ApplyUserRoleChange(identityID string, role TokenRole) {
	var kicks []func(string)
	m.mu.Lock()
	for _, device := range m.devices {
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

	for _, kick := range kicks {
		kick("role changed to observer")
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
		m.Release(ref.deviceID, ref.sessionID)
	}
}

// ReleaseOfflineDevice removes every session of a device whose slave just went
// offline. Unlike ReleaseDevice it releases each identity's cached forwarding
// port through onOwnerIdle instead of onIdle: the latter performs the slave's
// whole-device DELETE /connect, which would block on an unreachable slave and
// delay releasing the remaining devices.
func (m *PresenceManager) ReleaseOfflineDevice(deviceID string) {
	var kicks []func(string)
	identities := make(map[string]struct{})
	m.mu.Lock()
	device := m.devices[deviceID]
	if device != nil {
		for _, session := range device.sessions {
			for _, kick := range session.kicks {
				kicks = append(kicks, kick)
			}
			identities[session.Identity.ID] = struct{}{}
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

	for _, kick := range kicks {
		kick("device offline")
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
	m.mu.Lock()
	device := m.devices[deviceID]
	if device != nil {
		for _, session := range device.sessions {
			for _, kick := range session.kicks {
				kicks = append(kicks, kick)
			}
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

	for _, kick := range kicks {
		kick("device released")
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
	if record, ok := m.evicted[sessionID]; ok && record.DeviceID == deviceID {
		occ.State = OccupancyPreempted
		occ.Notice = &Notice{Reason: record.Reason, By: record.By, At: record.At}
	}
	// The caller's own deadline is max(leaseUntil, lastSeen + idle): it is
	// what the sweeper enforces and what a leased client must renew before.
	// An open stream exempts the session from reaping regardless of this
	// deadline, so reporting one would be a lie; omit it while streaming.
	if session := m.sessionLocked(deviceID, sessionID); session != nil && session.streams == 0 {
		expires := session.LastSeen.Add(cfg.IdleTimeout.Duration())
		if session.LeaseUntil.After(expires) {
			expires = session.LeaseUntil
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
	if !cfg.Enabled {
		return
	}
	idle := cfg.IdleTimeout.Duration()

	var kicks []func(string)
	var releases []string
	var ownerReleases []ownerRef

	m.mu.Lock()
	for deviceID, device := range m.devices {
		idleReaped := false
		idleIdentities := make(map[string]struct{})
		for sessionID, session := range device.sessions {
			// An open stream is activity: a session that keeps rendering must
			// not be reaped just because it sends no HTTP requests.
			if session.streams > 0 {
				continue
			}
			// A lease beats the idle rule: the session is reaped only after the
			// lease expired AND it went idle, i.e. its effective deadline is
			// max(leaseUntil, lastSeen + idle). A zero lease (never requested or
			// expired long ago) leaves the plain idle rule in charge.
			if now.After(session.LeaseUntil) && now.Sub(session.LastSeen) > idle {
				delete(device.sessions, sessionID)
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
				// Reaching the idle timeout releases the device immediately;
				// only an explicit leave gets the grace period.
				releases = append(releases, deviceID)
			}
			continue
		}
		// An identity whose last session was reaped must lose its port now,
		// even though another identity still keeps the device in use.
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
		if _, active := m.devices[deviceID]; !active {
			releases = append(releases, deviceID)
		}
	}
	for ref, since := range m.emptyOwners {
		if now.Sub(since) < releaseGrace {
			continue
		}
		delete(m.emptyOwners, ref)
		if m.hasIdentitySessionsLocked(ref.DeviceID, ref.IdentityID) {
			continue
		}
		ownerReleases = append(ownerReleases, ref)
	}
	for sessionID, record := range m.evicted {
		if now.Sub(record.At) > evictionTTL {
			delete(m.evicted, sessionID)
		}
	}
	m.mu.Unlock()

	for _, kick := range kicks {
		kick("device released after idle timeout")
	}
	for _, deviceID := range releases {
		if m.beforeIdleRelease != nil {
			m.beforeIdleRelease(deviceID)
		}
		// The release candidate was collected while the device was empty. A
		// request may have acquired it since: releasing now would close the adb
		// connection of the new session.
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
func presenceMiddleware(manager *PresenceManager) echo.MiddlewareFunc {
	return func(next echo.HandlerFunc) echo.HandlerFunc {
		return func(c echo.Context) error {
			deviceID := c.Param("device_id")
			if deviceID == "" || isPresenceEndpoint(c) {
				return next(c)
			}
			if c.Request().Method == http.MethodOptions {
				return next(c)
			}
			// The tunnel marker and the forwarded mode are independent of local
			// presence: a slave with presence disabled still has to keep an
			// upstream master's observers read-only.
			if isClusterPeerRequest(c) {
				if cluster.ProxiedReadOnly(c.Request()) {
					// The forwarded mode must hold for non-streaming requests too:
					// an observer cannot mutate the device just because the slave
					// skipped its local presence session.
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
			cfg := getAccessConfig().Presence
			identity, ok := identityFrom(c)
			if ok {
				ctx := context.WithValue(c.Request().Context(), streamOwnerContextKey{}, streamOwner{
					IdentityID: identity.ID,
					Source:     identity.Source,
				})
				c.SetRequest(c.Request().WithContext(ctx))
			}
			if ok && isObserverIdentity(&identity.Identity) {
				if isControlRequest(c) {
					return writePresenceError(c, &PresenceError{
						Status:    http.StatusForbidden,
						Code:      "readonly",
						Message:   "observer role cannot control the device",
						Occupancy: freeOccupancy(deviceID),
					})
				}
				// Mark streams read-only even when presence is disabled: the
				// device layer drops input for observer connections based on
				// this request context.
				ctx := cluster.WithPresenceReadOnly(c.Request().Context(), true)
				c.SetRequest(c.Request().WithContext(ctx))
			}
			if !cfg.Enabled || !ok {
				return next(c)
			}

			// An open device page keeps heartbeating after its slave goes
			// offline. Reject and drop that session here as well as in the
			// offline callback, otherwise a request racing the callback could
			// recreate it and hold the device until its idle timeout.
			if !isMetaRequest(c) && clusterDeviceUnavailable(deviceID) {
				if manager.HasDeviceSessions(deviceID) {
					manager.ReleaseOfflineDevice(deviceID)
				}
				return writePresenceError(c, &PresenceError{
					Status:    http.StatusNotFound,
					Code:      "device_not_found",
					Message:   "device not found",
					Occupancy: freeOccupancy(deviceID),
				})
			}

			if notice := manager.Eviction(deviceID, identity.SessionID); notice != nil {
				occ := manager.Occupancy(deviceID, &identity.Identity, identity.SessionID)
				occ.State = OccupancyPreempted
				occ.Notice = notice
				return writePresenceError(c, &PresenceError{
					Status:    http.StatusConflict,
					Code:      "preempted",
					Message:   "device session was preempted",
					Occupancy: occ,
				})
			}

			hasSession := false
			mode := AccessModeControl
			if existing, ok := manager.Mode(deviceID, identity.SessionID); ok {
				hasSession = true
				mode = existing
			}

			// An observer must stay an observer. Stream and info requests are
			// not control actions, but AcquireAuto would otherwise turn the
			// session into a controller and let it send input despite the
			// read-only handshake. Admin tokens are the only exception: a
			// control request may upgrade their observer session, while
			// takeover still depends on the takeover policy.
			if hasSession && mode == AccessModeReadOnly {
				if isControlRequest(c) {
					if !isAdminIdentity(&identity.Identity) {
						occ := manager.Occupancy(deviceID, &identity.Identity, identity.SessionID)
						return writePresenceError(c, &PresenceError{
							Status:    http.StatusForbidden,
							Code:      "readonly",
							Message:   "read-only session cannot control the device",
							Occupancy: occ,
						})
					}
				} else {
					manager.Touch(deviceID, identity.SessionID)
					ref := &presenceSessionRef{DeviceID: deviceID, SessionID: identity.SessionID}
					c.Set(presenceCtxKey, ref)
					ctx := context.WithValue(c.Request().Context(), presenceContextKey{}, ref)
					ctx = cluster.WithPresenceReadOnly(ctx, true)
					c.SetRequest(c.Request().WithContext(ctx))
					return next(c)
				}
			}

			if isPassiveRequest(c) {
				if !hasSession && isDeviceInfoRequest(c) {
					if perr := checkPresenceDevice(newDeviceInventory(), deviceID); perr != nil {
						return writePresenceError(c, perr)
					}
				}
				if hasSession {
					manager.Touch(deviceID, identity.SessionID)
					ref := &presenceSessionRef{DeviceID: deviceID, SessionID: identity.SessionID}
					c.Set(presenceCtxKey, ref)
					ctx := context.WithValue(c.Request().Context(), presenceContextKey{}, ref)
					ctx = cluster.WithPresenceReadOnly(ctx, mode == AccessModeReadOnly)
					c.SetRequest(c.Request().WithContext(ctx))
				}
				return next(c)
			}

			if !hasSession {
				if perr := checkPresenceDevice(newDeviceInventory(), deviceID); perr != nil {
					return writePresenceError(c, perr)
				}
			}

			remote := clientIP(c)
			ua := c.Request().UserAgent()
			var perr *PresenceError
			if isControlRequest(c) {
				// Admin tokens may take a busy device directly instead of
				// waiting for an explicit takeover request, but only when the
				// takeover policy allows it.
				_, perr = manager.Acquire(deviceID, *identity, AccessModeControl, canAutoTakeover(&identity.Identity, cfg), remote, ua)
			} else {
				_, perr = manager.AcquireAuto(deviceID, *identity, remote, ua)
			}
			if perr != nil {
				return writePresenceError(c, perr)
			}

			ref := &presenceSessionRef{DeviceID: deviceID, SessionID: identity.SessionID}
			c.Set(presenceCtxKey, ref)
			ctx := context.WithValue(c.Request().Context(), presenceContextKey{}, ref)
			mode, _ = manager.Mode(deviceID, identity.SessionID)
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
	// explicit lease on the device. Empty applies the default 12h lease for
	// API token/MCP control acquires that never had a lease; an existing
	// lease is kept and browser/anonymous/read-only callers stay on
	// idle_timeout.
	TTL string `json:"ttl,omitempty" example:"30m"`
}

// defaultLeaseTTL is the lease applied to an API token or MCP control acquire
// that omits ttl for a session that never had a lease, so API callers get a
// full day's usable device by default instead of dropping to idle_timeout after
// a few minutes. Browser/anonymous callers and read-only observers stay on
// idle_timeout so page heartbeats cannot pin devices for half a day.
const defaultLeaseTTL = 12 * time.Hour

// defaultLeaseFor returns the default lease for an explicit presence request:
// only API token / MCP control acquisitions get defaultLeaseTTL; browser,
// trusted-proxy, login, anonymous and read-only sessions keep idle_timeout.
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

// maxLeaseTTL bounds an explicit ttl lease. Without a cap an identity allowed
// to control a device (anonymous included) could pin it forever when takeover
// is disabled, and a crashed CI process would never lose the device to the
// idle sweeper. A day is long enough for real jobs; longer needs a manual
// release or a new acquire after the lease ends.
const maxLeaseTTL = 24 * time.Hour

// parseLeaseTTL validates the ttl field of a presence request: empty means
// "use the caller's default lease" (see acquireWithDefault), any other value
// must parse as a positive Go duration no longer than maxLeaseTTL.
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
	if !presenceEnabled() {
		return c.JSONPretty(http.StatusOK, APIResponse{Code: 0, Message: "ok", Data: freeOccupancy(deviceID)}, "  ")
	}
	identity, ok := identityFrom(c)
	if !ok {
		return c.JSONPretty(http.StatusInternalServerError, APIResponse{Code: 500, Message: "identity unavailable"}, "  ")
	}
	var req presencePutRequest
	if err := c.Bind(&req); err != nil {
		return c.JSONPretty(http.StatusBadRequest, APIResponse{Code: 400, Message: "invalid request body: " + err.Error()}, "  ")
	}
	if req.Mode == "" {
		req.Mode = AccessModeControl
	}
	if !req.Mode.Valid() {
		return c.JSONPretty(http.StatusBadRequest, APIResponse{Code: 400, Message: "invalid mode"}, "  ")
	}
	ttl, err := parseLeaseTTL(req.TTL)
	if err != nil {
		return c.JSONPretty(http.StatusBadRequest, APIResponse{Code: 400, Message: "invalid ttl: " + err.Error()}, "  ")
	}
	if req.Mode == AccessModeControl && !canOccupyDevice(&identity.Identity) {
		return c.JSONPretty(http.StatusForbidden, APIResponse{Code: http.StatusForbidden, Message: "nickname required to occupy devices"}, "  ")
	}
	if clusterDeviceUnavailable(deviceID) {
		if presenceManagerInstance.HasDeviceSessions(deviceID) {
			presenceManagerInstance.ReleaseOfflineDevice(deviceID)
		}
		return c.JSONPretty(http.StatusNotFound, APIResponse{Code: 404, Message: "device_not_found"}, "  ")
	}
	if _, hasSession := presenceManagerInstance.Mode(deviceID, identity.SessionID); !hasSession {
		if perr := checkPresenceDevice(newDeviceInventory(), deviceID); perr != nil {
			if perr.Status == http.StatusServiceUnavailable {
				slog.Warn("presence device inventory unavailable", "device_id", deviceID, "error", perr.Message)
				return c.JSONPretty(http.StatusServiceUnavailable, APIResponse{Code: 503, Message: perr.Code}, "  ")
			}
			return c.JSONPretty(http.StatusNotFound, APIResponse{Code: 404, Message: perr.Code}, "  ")
		}
	}
	occ, perr := presenceManagerInstance.acquireWithDefault(deviceID, *identity, req.Mode, req.Takeover, clientIP(c), c.Request().UserAgent(), ttl, defaultLeaseFor(identity, req.Mode))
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
	if presenceEnabled() {
		if identity, ok := identityFrom(c); ok {
			presenceManagerInstance.Release(deviceID, identity.SessionID)
		}
	}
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
		devices = presenceManagerInstance.Snapshot(&identity.Identity, identity.SessionID)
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
	if !presenceEnabled() {
		result := make(map[string]Occupancy, len(req.Devices))
		filter := deviceAccessFrom(c)
		for deviceID := range req.Devices {
			if filter.Allowed(deviceID) {
				result[deviceID] = freeOccupancy(deviceID)
			}
		}
		return c.JSONPretty(http.StatusOK, APIResponse{
			Code:    0,
			Message: "ok",
			Data:    map[string]any{"devices": result},
		}, "  ")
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
		if _, hasSession := presenceManagerInstance.Mode(entry.deviceID, identity.SessionID); hasSession {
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
