package webserver

import (
	"context"
	"net"
	"sync"
	"time"

	"github.com/gorilla/websocket"

	"github.com/uiautodev/uiautodev/webserver/cluster"
)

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
