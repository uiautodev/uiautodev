package cluster

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net"
	"net/http"
	"net/http/httputil"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/labstack/echo/v4"
	"github.com/uiautodev/uiautodev/webserver/device"
)

// DeviceRouteMiddleware routes requests for remote devices to their slave. It
// must run after Echo has matched the route so c.Param("device_id") is set.
func (m *Master) DeviceRouteMiddleware() echo.MiddlewareFunc {
	return func(next echo.HandlerFunc) echo.HandlerFunc {
		return func(c echo.Context) error {
			deviceID := c.Param("device_id")
			if deviceID == "" {
				return next(c)
			}
			slaveID, localID, ok := ParseGlobalDeviceID(deviceID)
			if !ok {
				return next(c)
			}
			path := c.Request().URL.Path
			switch {
			case strings.HasSuffix(path, "/meta") || strings.HasSuffix(path, "/presence"):
				// Occupancy and metadata are tracked by the master so its own
				// presence sessions stay authoritative for remote devices.
				return next(c)
			case path == "/api/v1/devices/"+deviceID && c.Request().Method == http.MethodGet:
				// Let the master's handler synthesize the response with the
				// global device ID.
				return next(c)
			case strings.HasSuffix(path, "/connect"):
				switch c.Request().Method {
				case http.MethodGet:
					// MYT devices expose a direct external host:adbPort endpoint;
					// proxy the slave response unchanged instead of building a
					// relay on the master/slave host.
					if dev, found := m.Device(deviceID); found && dev.DeviceType == device.DeviceKindMyT {
						return m.proxy(c, slaveID, localID, deviceID)
					}
					return m.handleRemoteConnect(c, slaveID, localID)
				case http.MethodDelete:
					// Release the slave endpoint this master opened, then let the
					// master handler drop the caller's cached endpoint. Presence
					// sessions are left alone.
					m.releaseRemoteConnect(slaveID, localID)
					return next(c)
				default:
					return writeAPI(c, http.StatusMethodNotAllowed, 405, "method not allowed", nil)
				}
			default:
				return m.proxy(c, slaveID, localID, deviceID)
			}
		}
	}
}

func isMediaRequest(path string) bool {
	return strings.HasPrefix(path, "/stream/") || strings.HasPrefix(path, "/proxy/devices/")
}

// proxiedStreamHook lets the web layer attach an outbound slave connection to
// the caller's presence session. The reverse proxy owns the websocket, so the
// device stream hook never sees it.
var proxiedStreamHook struct {
	mu sync.RWMutex
	fn func(ctx context.Context, conn net.Conn) func()
}

// SetProxiedStreamHook installs the hook that tracks connections proxied to a
// slave. Passing nil removes it.
func SetProxiedStreamHook(fn func(ctx context.Context, conn net.Conn) func()) {
	proxiedStreamHook.mu.Lock()
	proxiedStreamHook.fn = fn
	proxiedStreamHook.mu.Unlock()
}

func registerProxiedStream(ctx context.Context, conn net.Conn) func() {
	proxiedStreamHook.mu.RLock()
	fn := proxiedStreamHook.fn
	proxiedStreamHook.mu.RUnlock()
	if fn == nil {
		return nil
	}
	return fn(ctx, conn)
}

// trackedConn unregisters the presence stream when the transport closes the
// tunnel connection.
type trackedConn struct {
	net.Conn
	unregister func()
	once       sync.Once
}

func (c *trackedConn) Close() error {
	err := c.Conn.Close()
	c.once.Do(c.unregister)
	return err
}

// trackProxiedStream wraps a transport so every connection it opens for a media
// stream is registered with the presence hook. Without this, taking over or
// releasing a remote session would leave its already-open screen or terminal
// websocket writable.
func trackProxiedStream(transport http.RoundTripper) http.RoundTripper {
	base, ok := transport.(*http.Transport)
	if !ok {
		return transport
	}
	dial := base.DialContext
	if dial == nil {
		dialer := &net.Dialer{Timeout: 30 * time.Second, KeepAlive: 30 * time.Second}
		dial = dialer.DialContext
	}
	clone := base.Clone()
	clone.DialContext = func(ctx context.Context, network, addr string) (net.Conn, error) {
		conn, err := dial(ctx, network, addr)
		if err != nil {
			return nil, err
		}
		unregister := registerProxiedStream(ctx, conn)
		if unregister == nil {
			return conn, nil
		}
		return &trackedConn{Conn: conn, unregister: unregister}, nil
	}
	return clone
}

func (m *Master) proxy(c echo.Context, slaveID, localID, globalID string) error {
	kind := SessionControl
	path := c.Request().URL.Path
	if isMediaRequest(path) {
		kind = SessionMedia
	}
	if !m.slaveOnline(slaveID) {
		return writeAPI(c, http.StatusBadGateway, 502, "slave is offline", nil)
	}
	targetPath := legacySlaveActionPath(strings.Replace(path, "/"+globalID, "/"+localID, 1))
	// Task payloads from a slave carry slave-local device IDs. Rewrite them on
	// the two proxied task responses so clients can keep using the global ID
	// they used in the request path (and in /api/v1/tasks).
	rewriteTaskIDs := isTaskResponse(c.Request().Method, path)

	base, direct := m.slaveBaseURL(slaveID)
	transport := m.proxyTransport(slaveID, kind, direct != nil, c.Request().Method, path)
	if isMediaRequest(path) {
		transport = trackProxiedStream(transport)
	}
	var target *url.URL
	if direct != nil {
		parsed, err := url.Parse(base)
		if err != nil {
			return writeAPI(c, http.StatusBadGateway, 502, "invalid slave URL", nil)
		}
		target = parsed
	}

	proxy := &httputil.ReverseProxy{
		Transport:     transport,
		FlushInterval: -1,
		Rewrite: func(pr *httputil.ProxyRequest) {
			if direct != nil {
				pr.Out.URL.Scheme = target.Scheme
				pr.Out.URL.Host = target.Host
				pr.Out.Host = target.Host
			} else {
				pr.Out.URL.Scheme = "http"
				pr.Out.URL.Host = "slave"
				pr.Out.Host = "slave"
			}
			pr.Out.URL.Path = targetPath
			pr.Out.URL.RawPath = ""
			readOnly := PresenceReadOnly(pr.In.Context())
			pr.Out.Header.Del(PresenceModeHeader)
			// Cookie and any client supplied credentials never cross to the
			// slave: the master authenticates itself and owns device presence.
			pr.Out.Header.Del("Cookie")
			pr.Out.Header.Del("Authorization")
			pr.Out.Header.Del("X-Real-IP")
			pr.Out.Header.Del("X-Forwarded-For")
			if direct != nil {
				setDirectAuth(pr.Out, direct)
				if strings.TrimSpace(direct.Token) != "" {
					pr.Out.Header.Set(PresenceModeHeader, presenceModeForContext(pr.In.Context()))
				}
			}
			if readOnly {
				pr.Out.Header.Set(PresenceModeHeader, PresenceModeReadOnly)
			}
		},
		ModifyResponse: func(resp *http.Response) error {
			if direct != nil {
				resp.Header.Del("Set-Cookie")
				resp.Header.Del("WWW-Authenticate")
			}
			if rewriteTaskIDs && resp.Body != nil {
				body, err := io.ReadAll(resp.Body)
				_ = resp.Body.Close()
				if err == nil {
					body = rewriteTaskDeviceIDs(body, slaveID)
				}
				resp.Body = io.NopCloser(bytes.NewReader(body))
				resp.ContentLength = int64(len(body))
				resp.Header.Set("Content-Length", strconv.Itoa(len(body)))
			}
			return nil
		},
		ErrorHandler: func(w http.ResponseWriter, r *http.Request, err error) {
			writeJSON(w, http.StatusBadGateway, 502, "slave request failed: "+err.Error(), nil)
		},
	}
	proxy.ServeHTTP(c.Response(), c.Request())
	return nil
}

// legacySlaveActionPath rewrites canonical device action paths to the old
// underscore form before proxying. New slaves keep both registered, while this
// keeps a new master working with a slave that has not been upgraded yet. The
// browser request body cannot be replayed, so this rewrite is safer than a
// canonical-first retry in the reverse proxy.
//
// TODO: forward canonical paths once the legacy action aliases are removed.
func legacySlaveActionPath(path string) string {
	for canonical, legacy := range map[string]string{
		"/actions/press-key":  "/actions/press_key",
		"/actions/input-text": "/actions/input_text",
		"/actions/clear-text": "/actions/clear_text",
		"/actions/open-url":   "/actions/open_url",
	} {
		if strings.HasSuffix(path, canonical) {
			return strings.TrimSuffix(path, canonical) + legacy
		}
	}
	return path
}

// isTaskResponse reports whether a proxied device request returns task
// payloads whose device_id must be mapped into the master namespace.
func isTaskResponse(method, path string) bool {
	if method == http.MethodPost && strings.HasSuffix(path, "/apps") {
		return true
	}
	return method == http.MethodGet && strings.HasSuffix(path, "/tasks")
}

// rewriteTaskDeviceIDs rewrites every device_id in a task response. The two
// endpoints it is used for only carry Task or {tasks: []Task} payloads, so a
// recursive walk is enough and keeps the rewrite independent of the envelope
// shape.
func rewriteTaskDeviceIDs(body []byte, slaveID string) []byte {
	var payload any
	if err := json.Unmarshal(body, &payload); err != nil {
		return body
	}
	rewriteDeviceIDs(payload, slaveID)
	rewritten, err := json.Marshal(payload)
	if err != nil {
		return body
	}
	return rewritten
}

func rewriteDeviceIDs(value any, slaveID string) {
	switch node := value.(type) {
	case map[string]any:
		if id, ok := node["device_id"].(string); ok {
			node["device_id"] = GlobalTaskDeviceID(slaveID, id)
		}
		for _, child := range node {
			rewriteDeviceIDs(child, slaveID)
		}
	case []any:
		for _, child := range node {
			rewriteDeviceIDs(child, slaveID)
		}
	}
}

func writeJSON(w http.ResponseWriter, status, code int, message string, data json.RawMessage) {
	payload := map[string]any{
		"code":    code,
		"message": message,
	}
	if len(data) != 0 {
		payload["data"] = data
	}
	w.Header().Set("Content-Type", "application/json; charset=UTF-8")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(payload)
}
