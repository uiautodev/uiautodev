package webserver

import (
	"net/http"
)

// sessionLookup is the resolution result of an explicit session ID. ownerID is
// the identity that applied for the session; a shared-link viewer resolves the
// same session with a different caller ID.
type sessionLookup struct {
	deviceID string
	mode     DeviceAccessMode
	ownerID  string
}

// lookupSessionLocked resolves an explicit session ID for deviceID and records
// the activity. A device mismatch, an ended session and an unknown session are
// reported as structured errors. Caller must hold m.mu.
func (m *PresenceManager) lookupSessionLocked(sessionID, deviceID string) (sessionLookup, *PresenceError) {
	if device, session := m.locateSessionLocked(sessionID); session != nil {
		if deviceID != "" && device != deviceID {
			return sessionLookup{}, &PresenceError{Status: http.StatusForbidden, Code: "session_forbidden", Message: "session does not belong to this device", Occupancy: freeOccupancy(deviceID)}
		}
		session.LastSeen = m.now()
		delete(m.subscriberGrace, sessionID)
		m.markPersist()
		return sessionLookup{deviceID: device, mode: session.Mode, ownerID: session.Identity.ID}, nil
	}
	if record, ok := m.evicted[sessionID]; ok {
		if deviceID != "" && record.DeviceID != deviceID {
			return sessionLookup{}, &PresenceError{Status: http.StatusForbidden, Code: "session_forbidden", Message: "session does not belong to this device", Occupancy: freeOccupancy(deviceID)}
		}
		occ := m.sessionEndedOccupancy(record)
		if record.Reason == SessionEndPreempted {
			return sessionLookup{}, &PresenceError{Status: http.StatusConflict, Code: "preempted", Message: "device session was preempted", Occupancy: occ}
		}
		return sessionLookup{}, &PresenceError{Status: http.StatusGone, Code: "session_ended", Message: string(record.Reason), Occupancy: occ}
	}
	return sessionLookup{}, &PresenceError{Status: http.StatusNotFound, Code: "session_not_found", Message: "session not found", Occupancy: freeOccupancy(deviceID)}
}

// ResolveSession validates an explicit session ID for an HTTP request. The
// session ID is a bearer capability: anyone holding s-<session_id> uses the
// device with the applicant's mode, which is what makes the address bar link
// shareable. Only the applicant may change or end the session; handlers that
// need that distinction use ResolveSessionAccess.
func (m *PresenceManager) ResolveSession(sessionID, deviceID string) (DeviceAccessMode, *PresenceError) {
	m.mu.Lock()
	defer m.mu.Unlock()
	lookup, perr := m.lookupSessionLocked(sessionID, deviceID)
	return lookup.mode, perr
}

// ResolveSessionAccess resolves a session path for identityID and reports
// whether the caller applied for it. It is the single lookup the presence
// handlers use, so mode and ownership come from one consistent snapshot.
func (m *PresenceManager) ResolveSessionAccess(sessionID, deviceID, identityID string) (DeviceAccessMode, bool, *PresenceError) {
	m.mu.Lock()
	defer m.mu.Unlock()
	lookup, perr := m.lookupSessionLocked(sessionID, deviceID)
	if perr != nil {
		return "", false, perr
	}
	return lookup.mode, lookup.ownerID == identityID, nil
}

// OwnsSession reports whether identityID applied for sessionID. Only the
// applicant may change the session's mode or end it; everybody else holding
// the link just uses it.
func (m *PresenceManager) OwnsSession(sessionID, identityID string) bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	_, session := m.locateSessionLocked(sessionID)
	return session != nil && session.Identity.ID == identityID
}

// SessionOccupancy returns the occupancy of a live session, evaluated as its
// applicant so shared-link viewers see the same state as the owner. viewerID
// marks the result as shared when it differs from the applicant.
func (m *PresenceManager) SessionOccupancy(sessionID, viewerID string) (Occupancy, bool) {
	cfg := getAccessConfig().Presence
	m.mu.Lock()
	defer m.mu.Unlock()
	deviceID, session := m.locateSessionLocked(sessionID)
	if session == nil {
		return Occupancy{}, false
	}
	occ := m.occupancyLocked(deviceID, &session.Identity, sessionID, cfg)
	occ.Shared = viewerID != "" && viewerID != session.Identity.ID
	return occ, true
}
