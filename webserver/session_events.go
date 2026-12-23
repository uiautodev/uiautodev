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

// SubscribeSession attaches an event subscriber to the caller's live session.
// It returns the initial occupancy message and a detach function. The last
// detach schedules the grace-period release handled by the sweeper.
func (m *PresenceManager) SubscribeSession(sessionID string, identity requestIdentity, notify func(SessionEvent)) (SessionEvent, func(), *PresenceError) {
	cfg := getAccessConfig().Presence
	m.mu.Lock()
	defer m.mu.Unlock()
	if deviceID, session := m.locateSessionLocked(sessionID); session != nil {
		if session.Identity.ID != identity.Identity.ID {
			return SessionEvent{}, nil, &PresenceError{Status: http.StatusForbidden, Code: "session_forbidden", Message: "session belongs to another user", Occupancy: freeOccupancy(deviceID)}
		}
		occ := m.occupancyLocked(deviceID, &session.Identity, sessionID, cfg)
		if session.subscribers == nil {
			session.subscribers = make(map[int]func(SessionEvent))
		}
		m.nextKickID++
		subID := m.nextKickID
		session.subscribers[subID] = notify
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
				defer m.mu.Unlock()
				if current := m.sessionLocked(deviceID, sessionID); current != nil {
					delete(current.subscribers, subID)
					if len(current.subscribers) == 0 {
						m.subscriberGrace[sessionID] = m.now()
					}
				}
			})
		}
		return ev, detach, nil
	}
	if record, ok := m.evicted[sessionID]; ok {
		if record.OwnerID != "" && record.OwnerID != identity.Identity.ID {
			return SessionEvent{}, nil, &PresenceError{Status: http.StatusForbidden, Code: "session_forbidden", Message: "session belongs to another user", Occupancy: freeOccupancy(record.DeviceID)}
		}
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
		return ev, func() {}, nil
	}
	return SessionEvent{
		Type:      "error",
		Code:      "session_not_found",
		SessionID: sessionID,
	}, nil, nil
}

// sessionEventsHandler streams session lifecycle events over a WebSocket.
//
// Request: WebSocket `GET /stream/sessions/:session_id`
// Response: WebSocket<SessionEvent>
func sessionEventsHandler(c echo.Context) error {
	sessionID := c.Param("session_id")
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
	initial, detach, perr := presenceManagerInstance.SubscribeSession(sessionID, *identity, func(ev SessionEvent) {
		writeEvent(ev)
		if ev.Type == "session_ended" {
			closeWS()
		}
	})
	if perr != nil {
		ev := SessionEvent{Type: "error", Code: perr.Code, SessionID: sessionID, Occupancy: &perr.Occupancy, DeviceID: perr.Occupancy.DeviceID}
		if perr.Occupancy.Notice != nil {
			ev.Reason = SessionEndReason(perr.Occupancy.Notice.Reason)
			if perr.Occupancy.Notice.By.ID != "" {
				by := perr.Occupancy.Notice.By
				ev.By = &by
			}
		}
		if ev.DeviceID != "" && (filter != nil && !filter.Allowed(ev.DeviceID)) {
			ev.DeviceID = ""
			if ev.Occupancy != nil {
				occ := *ev.Occupancy
				occ.DeviceID = ""
				ev.Occupancy = &occ
			}
		}
		writeEvent(ev)
		closeWS()
		return nil
	}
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
