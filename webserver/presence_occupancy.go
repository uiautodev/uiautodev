package webserver

import (
	"sort"
	"time"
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
	// Shared marks an occupancy served through somebody else's shared session
	// link. Occupants and Mine then describe the applicant, so the viewer must
	// not offer owner-only actions such as requesting control.
	Shared bool `json:"shared,omitempty"`
	// SharedViewers lists the identities currently watching this session
	// through a shared link. The applicant's own tabs are not included; a
	// viewer sees the list as empty because the applicants' view is the owner's.
	SharedViewers []Occupant `json:"shared_viewers,omitempty"`
}

// freeOccupancy is the no-op occupancy reported when the caller has no session.
func freeOccupancy(deviceID string) Occupancy {
	cfg := getAccessConfig().Presence
	return Occupancy{
		DeviceID:   deviceID,
		State:      OccupancyFree,
		Takeover:   cfg.Takeover,
		Policy:     cfg.Takeover,
		CanObserve: cfg.AllowObservers,
	}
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
	if mySession != nil {
		occ.SharedViewers = m.sessionViewersLocked(mySession)
	}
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
