package cluster

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/labstack/echo/v4"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestLegacySlaveActionPath(t *testing.T) {
	cases := map[string]string{
		"/api/v1/devices/a-1/actions/press-key":  "/api/v1/devices/a-1/actions/press_key",
		"/api/v1/devices/a-1/actions/input-text": "/api/v1/devices/a-1/actions/input_text",
		"/api/v1/devices/a-1/actions/clear-text": "/api/v1/devices/a-1/actions/clear_text",
		"/api/v1/devices/a-1/actions/open-url":   "/api/v1/devices/a-1/actions/open_url",
		"/api/v1/devices/a-1/actions/tap":        "/api/v1/devices/a-1/actions/tap",
	}
	for path, want := range cases {
		assert.Equal(t, want, legacySlaveActionPath(path))
	}
}

func TestIsAppInstallRequest(t *testing.T) {
	assert.True(t, isAppInstallRequest(http.MethodPost, "/api/v1/devices/c-1/apps"))
	assert.False(t, isAppInstallRequest(http.MethodGet, "/api/v1/devices/c-1/apps"))
	assert.False(t, isAppInstallRequest(http.MethodPost, "/api/v1/devices/c-1/apps/com.x/start"))
	assert.False(t, isAppInstallRequest(http.MethodPost, "/api/v1/devices/c-1/actions/tap"))
}

func TestIsAppUninstallRequest(t *testing.T) {
	assert.True(t, isAppUninstallRequest(http.MethodDelete, "/api/v1/devices/c-1/apps/com.x"))
	assert.False(t, isAppUninstallRequest(http.MethodDelete, "/api/v1/devices/c-1/apps"))
	assert.False(t, isAppUninstallRequest(http.MethodPost, "/api/v1/devices/c-1/apps/com.x"))
	assert.False(t, isAppUninstallRequest(http.MethodDelete, "/api/v1/devices/c-1/apps/com.x/start"))
	assert.False(t, isAppUninstallRequest(http.MethodDelete, "/api/v1/devices/c-1/files/apps/y"))
	assert.False(t, isAppUninstallRequest(http.MethodDelete, "/api/v1/devices//apps/com.x"))
	assert.False(t, isAppUninstallRequest(http.MethodDelete, "/api/v1/devices/c-1/actions/tap"))
}

// TestProxyRewritesTaskDeviceIDsToGlobal keeps the ID inside a task payload in
// the same namespace as the ID the client used in the proxied request path.
func TestProxyRewritesTaskDeviceIDsToGlobal(t *testing.T) {
	slave := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch {
		case r.Method == http.MethodPost && strings.HasSuffix(r.URL.Path, "/apps"):
			w.WriteHeader(http.StatusAccepted)
			_, _ = w.Write([]byte(`{"code":0,"message":"accepted","data":{"id":"tsk_1","device_id":"a-1","type":"app-install","status":"queued","progress":{},"input":{}}}`))
		case r.Method == http.MethodGet && strings.HasSuffix(r.URL.Path, "/tasks"):
			_, _ = w.Write([]byte(`{"code":0,"message":"ok","data":{"tasks":[{"id":"tsk_1","device_id":"a-1"},{"id":"tsk_2","device_id":"r-nested-a-2"}]}}`))
		default:
			_, _ = w.Write([]byte(`{"code":0,"message":"ok"}`))
		}
	}))
	defer slave.Close()

	master := newDirectTestMaster(t, slave.URL)
	e := echo.New()
	e.Use(master.DeviceRouteMiddleware())
	notProxied := func(c echo.Context) error { return c.NoContent(http.StatusInternalServerError) }
	e.POST("/api/v1/devices/:device_id/apps", notProxied)
	e.GET("/api/v1/devices/:device_id/tasks", notProxied)
	server := httptest.NewServer(e)
	defer server.Close()

	globalID := GlobalDeviceID("s9", "a-1")
	resp, err := http.Post(server.URL+"/api/v1/devices/"+globalID+"/apps", "application/octet-stream", nil)
	require.NoError(t, err)
	defer resp.Body.Close()
	require.Equal(t, http.StatusAccepted, resp.StatusCode)
	var created struct {
		Data struct {
			DeviceID string `json:"device_id"`
		} `json:"data"`
	}
	require.NoError(t, json.NewDecoder(resp.Body).Decode(&created))
	assert.Equal(t, globalID, created.Data.DeviceID)

	listResp, err := http.Get(server.URL + "/api/v1/devices/" + globalID + "/tasks")
	require.NoError(t, err)
	defer listResp.Body.Close()
	var list struct {
		Data struct {
			Tasks []struct {
				DeviceID string `json:"device_id"`
			} `json:"tasks"`
		} `json:"data"`
	}
	require.NoError(t, json.NewDecoder(listResp.Body).Decode(&list))
	require.Len(t, list.Data.Tasks, 2)
	assert.Equal(t, globalID, list.Data.Tasks[0].DeviceID)
	// A nested master's task already carries its global ID; do not double-wrap.
	assert.Equal(t, "r-nested-a-2", list.Data.Tasks[1].DeviceID)
}

func TestProxyRewritesCanonicalActionForOldSlave(t *testing.T) {
	var receivedPath string
	slave := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		receivedPath = r.URL.Path
		if !strings.HasSuffix(r.URL.Path, "/actions/open_url") {
			w.WriteHeader(http.StatusNotFound)
			_, _ = w.Write([]byte(`{"code":404,"message":"Not Found"}`))
			return
		}
		_, _ = w.Write([]byte(`{"code":0,"message":"ok"}`))
	}))
	defer slave.Close()

	master := newDirectTestMaster(t, slave.URL)
	e := echo.New()
	e.Use(master.DeviceRouteMiddleware())
	e.POST("/api/v1/devices/:device_id/actions/open-url", func(c echo.Context) error {
		return c.NoContent(http.StatusInternalServerError)
	})
	server := httptest.NewServer(e)
	defer server.Close()

	globalID := GlobalDeviceID("s9", "a-1")
	resp, err := http.Post(server.URL+"/api/v1/devices/"+globalID+"/actions/open-url",
		"application/json", strings.NewReader(`{"url":"https://example.com"}`))
	require.NoError(t, err)
	defer resp.Body.Close()
	require.Equal(t, http.StatusOK, resp.StatusCode)
	assert.Equal(t, "/api/v1/devices/a-1/actions/open_url", receivedPath)
}

func TestProxyTransportGivesAppInstallsALongerHeaderTimeout(t *testing.T) {
	master := &Master{}
	timeoutOf := func(method, path string) time.Duration {
		transport, ok := master.proxyTransport("s1", SessionControl, false, method, path).(*http.Transport)
		require.True(t, ok)
		return transport.ResponseHeaderTimeout
	}

	assert.Equal(t, appInstallProxyTimeout, timeoutOf(http.MethodPost, "/api/v1/devices/c-1/apps"))
	assert.Equal(t, appUninstallProxyTimeout, timeoutOf(http.MethodDelete, "/api/v1/devices/c-1/apps/com.x"))
	assert.Equal(t, slaveResponseHeaderTimeout, timeoutOf(http.MethodGet, "/api/v1/devices/c-1/apps"))
	assert.Equal(t, slaveResponseHeaderTimeout, timeoutOf(http.MethodPost, "/api/v1/devices/c-1/actions/tap"))
	// The server bounds a URL download at 30 minutes, so the proxy must wait at
	// least that long plus headroom for a slow upload.
	assert.GreaterOrEqual(t, appInstallProxyTimeout, 40*time.Minute)
	// The device-side uninstall timeout is one minute, so the proxy must wait
	// longer than the default 30s and cover that deadline.
	assert.Greater(t, appUninstallProxyTimeout, time.Minute)
}

func TestProxyTransportClonesDirectClientForAppInstalls(t *testing.T) {
	shared := &http.Transport{ResponseHeaderTimeout: slaveResponseHeaderTimeout}
	master := &Master{slaves: map[string]*slaveState{
		"s1": {
			record:       SlaveRecord{ID: "s1", Mode: SlaveModeDirect, Direct: &DirectConfig{URL: "http://slave.example.com"}},
			directClient: &http.Client{Transport: shared},
		},
	}}

	install, ok := master.proxyTransport("s1", SessionControl, true, http.MethodPost, "/api/v1/devices/c-1/apps").(*http.Transport)
	require.True(t, ok)
	assert.Equal(t, appInstallProxyTimeout, install.ResponseHeaderTimeout)
	assert.NotSame(t, shared, install)

	uninstall, ok := master.proxyTransport("s1", SessionControl, true, http.MethodDelete, "/api/v1/devices/c-1/apps/com.x").(*http.Transport)
	require.True(t, ok)
	assert.Equal(t, appUninstallProxyTimeout, uninstall.ResponseHeaderTimeout)
	assert.NotSame(t, shared, uninstall)

	list, ok := master.proxyTransport("s1", SessionControl, true, http.MethodGet, "/api/v1/devices/c-1/apps").(*http.Transport)
	require.True(t, ok)
	assert.Same(t, shared, list)
}

// TestProxyAppliesInstallTimeoutOnlyToAppUploads proves the proxy really uses
// the install timeout: with it shortened, a slow app upload times out while the
// same slow response on another route still succeeds with the default timeout.
func TestProxyAppliesInstallTimeoutOnlyToAppUploads(t *testing.T) {
	slave := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		time.Sleep(150 * time.Millisecond)
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"code":0,"message":"ok","data":{}}`))
	}))
	defer slave.Close()

	master := NewMaster(newMemoryStore(), MasterConfig{Version: "test"})
	defer master.Close()
	record := SlaveRecord{ID: "s9", Name: "slow", Mode: SlaveModeDirect, Direct: &DirectConfig{URL: slave.URL}}
	master.mu.Lock()
	master.slaves["s9"] = &slaveState{record: record, directOnline: true, directClient: newDirectClient(record)}
	master.mu.Unlock()

	original := appInstallProxyTimeout
	appInstallProxyTimeout = 50 * time.Millisecond
	t.Cleanup(func() { appInstallProxyTimeout = original })

	e := echo.New()
	e.Use(master.DeviceRouteMiddleware())
	notProxied := func(c echo.Context) error { return c.NoContent(http.StatusTeapot) }
	e.POST("/api/v1/devices/:device_id/apps", notProxied)
	e.POST("/api/v1/devices/:device_id/actions/tap", notProxied)
	server := httptest.NewServer(e)
	defer server.Close()

	status := func(path string) int {
		resp, err := http.Post(server.URL+path, "application/octet-stream", nil)
		require.NoError(t, err)
		defer resp.Body.Close()
		return resp.StatusCode
	}
	globalID := GlobalDeviceID("s9", "a-1")

	assert.Equal(t, http.StatusBadGateway, status("/api/v1/devices/"+globalID+"/apps"))
	assert.Equal(t, http.StatusOK, status("/api/v1/devices/"+globalID+"/actions/tap"))
}

// newDirectTestMaster registers a direct-mode slave that points at slaveURL.
func newDirectTestMaster(t *testing.T, slaveURL string) *Master {
	t.Helper()
	master := NewMaster(newMemoryStore(), MasterConfig{Version: "test"})
	t.Cleanup(master.Close)
	record := SlaveRecord{ID: "s9", Name: "test", Mode: SlaveModeDirect, Direct: &DirectConfig{URL: slaveURL}}
	master.mu.Lock()
	master.slaves["s9"] = &slaveState{record: record, directOnline: true, directClient: newDirectClient(record)}
	master.mu.Unlock()
	return master
}

func TestWithTunnelRequestMarksContext(t *testing.T) {
	assert.False(t, IsTunnelRequest(context.Background()))

	var marked bool
	withTunnelRequest(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		marked = IsTunnelRequest(r.Context())
	})).ServeHTTP(httptest.NewRecorder(), httptest.NewRequest(http.MethodGet, "/", nil))

	assert.True(t, marked)
}

// TestRemotePresenceStaysOnMaster makes sure remote occupancy updates the
// master's presence manager instead of being forwarded to the slave, which
// would leave the master's session hanging until its idle timeout.
func TestRemotePresenceStaysOnMaster(t *testing.T) {
	var proxied atomic.Int32
	slave := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		proxied.Add(1)
		_, _ = w.Write([]byte(`{"code":0,"message":"ok","data":{}}`))
	}))
	defer slave.Close()

	master := newDirectTestMaster(t, slave.URL)
	e := echo.New()
	e.Use(master.DeviceRouteMiddleware())
	local := func(c echo.Context) error { return c.NoContent(http.StatusNoContent) }
	e.PUT("/api/v1/devices/:device_id/presence", local)
	e.DELETE("/api/v1/devices/:device_id/presence", local)
	server := httptest.NewServer(e)
	defer server.Close()

	globalID := GlobalDeviceID("s9", "a-1")
	for _, method := range []string{http.MethodPut, http.MethodDelete} {
		req, err := http.NewRequest(method, server.URL+"/api/v1/devices/"+globalID+"/presence", nil)
		require.NoError(t, err)
		resp, err := http.DefaultClient.Do(req)
		require.NoError(t, err)
		_ = resp.Body.Close()
		assert.Equal(t, http.StatusNoContent, resp.StatusCode)
	}
	assert.Zero(t, proxied.Load(), "presence requests must not reach the slave")
}

// TestRemoteDisconnectReleasesSlaveAndMaster verifies DELETE /connect closes the
// slave endpoint and still runs the master's handler so its own sessions drop.
func TestRemoteDisconnectReleasesSlaveAndMaster(t *testing.T) {
	var proxied atomic.Int32
	slave := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		proxied.Add(1)
		_, _ = w.Write([]byte(`{"code":0,"message":"ok","data":{}}`))
	}))
	defer slave.Close()

	master := newDirectTestMaster(t, slave.URL)
	e := echo.New()
	e.Use(master.DeviceRouteMiddleware())
	e.DELETE("/api/v1/devices/:device_id/connect", func(c echo.Context) error {
		return c.NoContent(http.StatusNoContent)
	})
	server := httptest.NewServer(e)
	defer server.Close()

	req, err := http.NewRequest(http.MethodDelete, server.URL+"/api/v1/devices/"+GlobalDeviceID("s9", "a-1")+"/connect", nil)
	require.NoError(t, err)
	resp, err := http.DefaultClient.Do(req)
	require.NoError(t, err)
	defer resp.Body.Close()

	assert.Equal(t, http.StatusNoContent, resp.StatusCode, "the master handler must still run")
	assert.Equal(t, int32(1), proxied.Load(), "the slave endpoint must be released")
}

// TestRemoteConnectPropagatesSlaveRefusal proves a busy slave is reported as
// busy instead of the old misleading 404 "device not found".
func TestRemoteConnectPropagatesSlaveRefusal(t *testing.T) {
	slave := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusLocked)
		_, _ = w.Write([]byte(`{"code":423,"message":"device_busy","data":{"state":"busy"}}`))
	}))
	defer slave.Close()

	master := newDirectTestMaster(t, slave.URL)
	e := echo.New()
	e.Use(master.DeviceRouteMiddleware())
	e.GET("/api/v1/devices/:device_id/connect", func(c echo.Context) error {
		return c.NoContent(http.StatusInternalServerError)
	})
	server := httptest.NewServer(e)
	defer server.Close()

	resp, err := http.Get(server.URL + "/api/v1/devices/" + GlobalDeviceID("s9", "a-1") + "/connect")
	require.NoError(t, err)
	defer resp.Body.Close()

	assert.Equal(t, http.StatusLocked, resp.StatusCode)
	var body struct {
		Code    int            `json:"code"`
		Message string         `json:"message"`
		Data    map[string]any `json:"data"`
	}
	require.NoError(t, json.NewDecoder(resp.Body).Decode(&body))
	assert.Equal(t, http.StatusLocked, body.Code)
	assert.Equal(t, "device_busy", body.Message)
	assert.Equal(t, "busy", body.Data["state"])
}

// TestProxyForwardsPresenceMode keeps remote observers read-only: the slave
// skips its own presence check for cluster traffic, so the master must pass the
// caller's mode along for bidirectional streams.
func TestProxyForwardsPresenceMode(t *testing.T) {
	var gotMode string
	slave := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotMode = r.Header.Get(PresenceModeHeader)
		_, _ = w.Write([]byte(`{"code":0,"message":"ok","data":{}}`))
	}))
	defer slave.Close()

	master := newDirectTestMaster(t, slave.URL)
	e := echo.New()
	e.Use(func(next echo.HandlerFunc) echo.HandlerFunc {
		return func(c echo.Context) error {
			if c.Request().Header.Get("X-Test-Readonly") == "1" {
				ctx := WithPresenceReadOnly(c.Request().Context(), true)
				c.SetRequest(c.Request().WithContext(ctx))
			}
			return next(c)
		}
	})
	e.Use(master.DeviceRouteMiddleware())
	e.GET("/stream/devices/:device_id/screen/frames", func(c echo.Context) error {
		return c.NoContent(http.StatusOK)
	})
	server := httptest.NewServer(e)
	defer server.Close()

	url := server.URL + "/stream/devices/" + GlobalDeviceID("s9", "a-1") + "/screen/frames"
	do := func(readOnly, spoofed bool) {
		req, err := http.NewRequest(http.MethodGet, url, nil)
		require.NoError(t, err)
		if readOnly {
			req.Header.Set("X-Test-Readonly", "1")
		}
		if spoofed {
			req.Header.Set(PresenceModeHeader, PresenceModeReadOnly)
		}
		resp, err := http.DefaultClient.Do(req)
		require.NoError(t, err)
		_ = resp.Body.Close()
	}

	// A client cannot hand itself a read-only header through the master.
	do(false, true)
	assert.Empty(t, gotMode)

	do(true, false)
	assert.Equal(t, PresenceModeReadOnly, gotMode)
}

// TestRemoteConnectKeepsNotFoundForMissingDevices keeps 404 meaning "no such
// device" so callers can still tell it apart from a presence refusal.
func TestRemoteConnectKeepsNotFoundForMissingDevices(t *testing.T) {
	slave := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusNotFound)
		_, _ = w.Write([]byte(`{"code":404,"message":"device not found"}`))
	}))
	defer slave.Close()

	master := newDirectTestMaster(t, slave.URL)
	e := echo.New()
	e.Use(master.DeviceRouteMiddleware())
	e.GET("/api/v1/devices/:device_id/connect", func(c echo.Context) error {
		return c.NoContent(http.StatusInternalServerError)
	})
	server := httptest.NewServer(e)
	defer server.Close()

	resp, err := http.Get(server.URL + "/api/v1/devices/" + GlobalDeviceID("s9", "a-1") + "/connect")
	require.NoError(t, err)
	defer resp.Body.Close()

	assert.Equal(t, http.StatusNotFound, resp.StatusCode)
	var body struct {
		Message string `json:"message"`
	}
	require.NoError(t, json.NewDecoder(resp.Body).Decode(&body))
	assert.Equal(t, "device not found", body.Message)
}

// TestDirectProxyUsesBearerTokenAndPresenceMode makes sure direct-mode traffic
// authenticates with the slave API token, strips client credentials and cookies,
// and always tells the slave which presence mode applies.
func TestDirectProxyUsesBearerTokenAndPresenceMode(t *testing.T) {
	type captured struct {
		auth, cookie, mode string
	}
	seen := make(chan captured, 4)
	slave := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		seen <- captured{
			auth:   r.Header.Get("Authorization"),
			cookie: r.Header.Get("Cookie"),
			mode:   r.Header.Get(PresenceModeHeader),
		}
		_, _ = w.Write([]byte(`{"code":0,"message":"ok","data":{}}`))
	}))
	defer slave.Close()

	master := NewMaster(newMemoryStore(), MasterConfig{Version: "test"})
	defer master.Close()
	record := SlaveRecord{
		ID:   "s9",
		Name: "direct",
		Mode: SlaveModeDirect,
		Direct: &DirectConfig{
			URL:      slave.URL,
			Token:    "ua-slave-token",
			Username: "user",
			Password: "pass",
		},
	}
	master.mu.Lock()
	master.slaves["s9"] = &slaveState{record: record, directOnline: true, directClient: newDirectClient(record)}
	master.mu.Unlock()

	e := echo.New()
	e.Use(func(next echo.HandlerFunc) echo.HandlerFunc {
		return func(c echo.Context) error {
			if c.Request().Header.Get("X-Test-Readonly") == "1" {
				ctx := WithPresenceReadOnly(c.Request().Context(), true)
				c.SetRequest(c.Request().WithContext(ctx))
			}
			return next(c)
		}
	})
	e.Use(master.DeviceRouteMiddleware())
	e.GET("/stream/devices/:device_id/screen/frames", func(c echo.Context) error {
		return c.NoContent(http.StatusOK)
	})
	server := httptest.NewServer(e)
	defer server.Close()

	url := server.URL + "/stream/devices/" + GlobalDeviceID("s9", "a-1") + "/screen/frames"
	do := func(readOnly bool) captured {
		req, err := http.NewRequest(http.MethodGet, url, nil)
		require.NoError(t, err)
		req.Header.Set("Authorization", "Bearer client-forged")
		req.Header.Set("Cookie", "ua_sid=forged")
		req.Header.Set(PresenceModeHeader, PresenceModeReadOnly)
		if readOnly {
			req.Header.Set("X-Test-Readonly", "1")
		}
		resp, err := http.DefaultClient.Do(req)
		require.NoError(t, err)
		_ = resp.Body.Close()
		select {
		case got := <-seen:
			return got
		case <-time.After(time.Second):
			t.Fatal("slave was not called")
			return captured{}
		}
	}

	control := do(false)
	assert.Equal(t, "Bearer ua-slave-token", control.auth, "the slave token must win over Basic Auth and forged client auth")
	assert.Empty(t, control.cookie)
	assert.Equal(t, PresenceModeControl, control.mode, "a controller must not be downgraded by a spoofed header")

	observer := do(true)
	assert.Equal(t, "Bearer ua-slave-token", observer.auth)
	assert.Empty(t, observer.cookie)
	assert.Equal(t, PresenceModeReadOnly, observer.mode)
}

// TestDirectPollerUsesBearerToken covers the polling side: every direct request
// made by the master itself must use the stored slave API token.
func TestDirectPollerUsesBearerToken(t *testing.T) {
	auths := make(chan string, 64)
	slave := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		auths <- r.Header.Get("Authorization")
		w.Header().Set("Content-Type", "application/json")
		var data any = []any{}
		switch r.URL.Path {
		case "/api/v1/cluster/info":
			data = map[string]any{"node_id": "node-slave", "version": "1.0.0"}
		case "/api/v1/devices":
			data = []any{}
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"code": 0, "message": "ok", "data": data})
	}))
	defer slave.Close()

	master := NewMaster(newMemoryStore(), MasterConfig{Version: "test", NodeID: "node-master"})
	defer master.Close()
	record := SlaveRecord{
		ID:   "s-poll",
		Name: "poll",
		Mode: SlaveModeDirect,
		Direct: &DirectConfig{
			URL:      slave.URL,
			Token:    "ua-poll-token",
			Username: "user",
			Password: "pass",
		},
	}
	master.ensureState(record)
	master.refreshSnapshot(record.ID)

	count := len(auths)
	require.NotZero(t, count, "the poller must have contacted the slave")
	for i := 0; i < count; i++ {
		assert.Equal(t, "Bearer ua-poll-token", <-auths)
	}
}
