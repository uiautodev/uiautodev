package webserver

import (
	"net/http"
	"sync"
	"time"

	"github.com/gorilla/websocket"
	"github.com/labstack/echo/v4"
)

var sessionEventsUpgrader = websocket.Upgrader{
	CheckOrigin: func(*http.Request) bool { return true },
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

// SubscribeSession attaches an event subscriber to a live session. The session
// ID is a bearer capability, so every viewer of a shared link subscribes here;
// the occupancy is evaluated as the applicant and marked shared for viewers.
// It returns the initial message, a detach function and whether the subscriber
// is a shared-link viewer (whose arrival the applicant can see). The last
// detach schedules the grace-period release handled by the sweeper.
func (m *PresenceManager) SubscribeSession(sessionID string, identity Identity, notify func(SessionEvent)) (SessionEvent, func(), bool) {
	cfg := getAccessConfig().Presence
	m.mu.Lock()
	defer m.mu.Unlock()
	if deviceID, session := m.locateSessionLocked(sessionID); session != nil {
		occ := m.occupancyLocked(deviceID, &session.Identity, sessionID, cfg)
		viewer := identity.ID != "" && identity.ID != session.Identity.ID
		occ.Shared = viewer
		if session.subscribers == nil {
			session.subscribers = make(map[int]sessionSubscriber)
		}
		m.nextKickID++
		subID := m.nextKickID
		session.subscribers[subID] = sessionSubscriber{notify: notify, identity: identity}
		delete(m.subscriberGrace, sessionID)
		ev := SessionEvent{
			Type:      "session",
			SessionID: sessionID,
			DeviceID:  deviceID,
			Mode:      session.Mode,
			Occupancy: &occ,
		}
		var once sync.Once
		detach := func() {
			once.Do(func() {
				m.mu.Lock()
				current := m.sessionLocked(deviceID, sessionID)
				viewerLeft := false
				if current != nil {
					if sub, ok := current.subscribers[subID]; ok {
						viewerLeft = sub.identity.ID != "" && sub.identity.ID != current.Identity.ID
					}
					delete(current.subscribers, subID)
					if len(current.subscribers) == 0 {
						m.subscriberGrace[sessionID] = m.now()
					}
				}
				m.mu.Unlock()
				if viewerLeft {
					m.announceSessionViewers(sessionID)
				}
			})
		}
		return ev, detach, viewer
	}
	if record, ok := m.evicted[sessionID]; ok {
		occ := m.sessionEndedOccupancy(record)
		ev := SessionEvent{
			Type:      "error",
			Code:      "session_ended",
			SessionID: sessionID,
			DeviceID:  record.DeviceID,
			Reason:    record.Reason,
			Occupancy: &occ,
		}
		if record.By.ID != "" {
			by := record.By
			ev.By = &by
		}
		return ev, func() {}, false
	}
	return SessionEvent{
		Type:      "error",
		Code:      "session_not_found",
		SessionID: sessionID,
	}, nil, false
}

// sessionEventsHandler streams session lifecycle events over a WebSocket.
//
// Request: WebSocket `GET /stream/sessions/:session_id`
// Response: WebSocket<SessionEvent>
func sessionEventsHandler(c echo.Context) error {
	sessionID := c.Param("session_id")
	// A shared-link viewer may hold no nickname; the session ID itself is the
	// capability, so any valid identity can subscribe. The identity only marks
	// the occupancy as shared so the viewer hides owner-only actions.
	identity, ok := identityFrom(c)
	if !ok {
		return c.JSON(http.StatusInternalServerError, APIResponse{Code: 500, Message: "identity unavailable"})
	}
	ws, err := sessionEventsUpgrader.Upgrade(c.Response(), c.Request(), nil)
	if err != nil {
		return err
	}
	defer ws.Close()

	var writeMu sync.Mutex
	writeEvent := func(ev SessionEvent) bool {
		writeMu.Lock()
		defer writeMu.Unlock()
		_ = ws.SetWriteDeadline(time.Now().Add(5 * time.Second))
		if err := ws.WriteJSON(ev); err != nil {
			return false
		}
		return true
	}
	var closeOnce sync.Once
	closeWS := func() {
		closeOnce.Do(func() {
			writeMu.Lock()
			_ = ws.WriteControl(websocket.CloseMessage, websocket.FormatCloseMessage(4001, "session ended"), time.Now().Add(2*time.Second))
			writeMu.Unlock()
			_ = ws.Close()
		})
	}

	filter := deviceAccessFrom(c)
	initial, detach, viewer := presenceManagerInstance.SubscribeSession(sessionID, identity.Identity, func(ev SessionEvent) {
		writeEvent(ev)
		if ev.Type == "session_ended" {
			closeWS()
		}
	})
	if initial.Type == "error" {
		if initial.DeviceID != "" && (filter != nil && !filter.Allowed(initial.DeviceID)) {
			initial.DeviceID = ""
			if initial.Occupancy != nil {
				occ := *initial.Occupancy
				occ.DeviceID = ""
				initial.Occupancy = &occ
			}
		}
		writeEvent(initial)
		closeWS()
		return nil
	}
	if detach != nil {
		defer detach()
	}
	if initial.DeviceID != "" && (filter != nil && !filter.Allowed(initial.DeviceID)) {
		writeEvent(SessionEvent{Type: "error", Code: "session_not_found", SessionID: sessionID})
		closeWS()
		return nil
	}
	if !writeEvent(initial) {
		return nil
	}
	if viewer {
		// Let the applicant's open device page see the new shared-link viewer.
		presenceManagerInstance.announceSessionViewers(sessionID)
	}

	done := make(chan struct{})
	go func() {
		defer close(done)
		ws.SetReadLimit(1024)
		_ = ws.SetReadDeadline(time.Now().Add(70 * time.Second))
		ws.SetPongHandler(func(string) error {
			return ws.SetReadDeadline(time.Now().Add(70 * time.Second))
		})
		for {
			if _, _, err := ws.ReadMessage(); err != nil {
				return
			}
		}
	}()

	ticker := time.NewTicker(25 * time.Second)
	defer ticker.Stop()
	for {
		select {
		case <-done:
			closeWS()
			return nil
		case <-ticker.C:
			writeMu.Lock()
			err := ws.WriteControl(websocket.PingMessage, nil, time.Now().Add(2*time.Second))
			writeMu.Unlock()
			if err != nil {
				closeWS()
				return nil
			}
		}
	}
}
