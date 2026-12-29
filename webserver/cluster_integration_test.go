package webserver

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"image/png"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/gorilla/websocket"
	"github.com/labstack/echo/v4"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/uiautodev/uiautodev/webserver/cluster"
	"github.com/uiautodev/uiautodev/webserver/device"
)

func waitForCondition(t *testing.T, timeout time.Duration, check func() bool) {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		if check() {
			return
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatal("condition not met before timeout")
}

func TestClusterDeviceAggregation(t *testing.T) {
	SetConfigFile(filepath.Join(t.TempDir(), "config.json"))
	defer SetConfigFile("")
	defer func() { managementAuthDisabled = false }()

	const (
		slaveID = "slave001"
		secret  = "integration-secret" // pragma: allowlist secret
	)
	store := newClusterStore()
	require.NoError(t, store.SaveSlave(cluster.SlaveRecord{
		ID:        slaveID,
		Name:      "Office LAN",
		TokenHash: cluster.HashSecret(secret),
		CreatedAt: time.Now(),
	}))

	e := CreateEchoServerWithConfig(ServerConfig{
		DisablePluginAuth: true,
		Audience:          AudienceServer,
	})
	server := httptest.NewServer(e)
	defer server.Close()
	defer func() {
		if master := getActiveClusterMaster(); master != nil {
			master.Close()
		}
	}()

	slaveHandler := http.NewServeMux()
	slaveHandler.HandleFunc("/api/v1/cluster/devices", func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{
			"code": 0,
			"data": cluster.Snapshot{Devices: []cluster.Device{{
				ID:       "d-demo",
				Platform: "demo",
				Props:    map[string]any{"serial": "demo", "model": "Remote Demo"},
			}}},
		})
	})
	slaveHandler.HandleFunc("/api/v1/devices/d-demo", func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{
			"code": 0,
			"data": map[string]any{
				"platform": "demo",
				"id":       "d-demo",
				"props":    map[string]any{"serial": "demo", "model": "Remote Demo"},
			},
		})
	})
	slaveHandler.HandleFunc("/api/v1/devices/d-demo/shell", func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{
			"code": 0,
			"data": map[string]any{"output": "remote-shell-ok"},
		})
	})

	agent, err := cluster.NewAgent(cluster.AgentConfig{
		MasterURL: server.URL,
		Token:     cluster.NewToken(slaveID, secret),
		Name:      "Office LAN",
	}, slaveHandler)
	require.NoError(t, err)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	agent.Start(ctx)
	defer agent.Stop()

	remoteID := cluster.GlobalDeviceID(slaveID, "d-demo")
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		if master := getActiveClusterMaster(); master != nil {
			for _, dev := range master.RemoteDevices("demo") {
				if dev.ID == remoteID {
					goto ready
				}
			}
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatal("remote device was not aggregated")
ready:

	resp, err := http.Get(server.URL + "/api/v1/devices?platform=demo")
	require.NoError(t, err)
	defer resp.Body.Close()
	var list struct {
		Code int         `json:"code"`
		Data []APIDevice `json:"data"`
	}
	require.NoError(t, json.NewDecoder(resp.Body).Decode(&list))
	var found *APIDevice
	for i := range list.Data {
		if list.Data[i].ID == remoteID {
			found = &list.Data[i]
			break
		}
	}
	require.NotNil(t, found)
	assert.True(t, found.Remote)
	assert.Equal(t, "Office LAN", found.SlaveName)
	assert.Equal(t, "demo", found.Props["serial"])

	resp, err = http.Get(server.URL + "/api/v1/devices/" + remoteID)
	require.NoError(t, err)
	defer resp.Body.Close()
	var info struct {
		Data APIDevice `json:"data"`
	}
	require.NoError(t, json.NewDecoder(resp.Body).Decode(&info))
	assert.Equal(t, remoteID, info.Data.ID)
	assert.True(t, info.Data.Remote)

	remoteDev, err := device.NewDevice(remoteID)
	require.NoError(t, err)
	output, err := runDeviceShell(remoteDev, "echo hi", 5000)
	require.NoError(t, err)
	assert.Equal(t, "remote-shell-ok", output)

	resp, err = http.Get(server.URL + "/api/v1/server/config")
	require.NoError(t, err)
	defer resp.Body.Close()
	var cfg struct {
		Data ServerConfig `json:"data"`
	}
	require.NoError(t, json.NewDecoder(resp.Body).Decode(&cfg))
	assert.NotNil(t, getActiveClusterMaster())
}

func TestClusterDemoDeviceEndToEnd(t *testing.T) {
	SetConfigFile(filepath.Join(t.TempDir(), "config.json"))
	defer SetConfigFile("")
	defer func() { managementAuthDisabled = false }()

	const (
		slaveID = "demoslave"
		secret  = "demo-secret" // pragma: allowlist secret
	)
	store := newClusterStore()
	require.NoError(t, store.SaveSlave(cluster.SlaveRecord{
		ID:        slaveID,
		Name:      "Demo LAN",
		TokenHash: cluster.HashSecret(secret),
		CreatedAt: time.Now(),
	}))

	snapshotCache.mu.Lock()
	snapshotCache.at = time.Time{}
	snapshotCache.data = cluster.Snapshot{}
	snapshotCache.mu.Unlock()

	slaveEcho := CreateEchoServerWithConfig(ServerConfig{
		NodeID:            "node-slave",
		Audience:          AudienceServer,
		DisablePluginAuth: true,
	})
	masterEcho := CreateEchoServerWithConfig(ServerConfig{
		NodeID:            "node-master",
		Audience:          AudienceServer,
		DisablePluginAuth: true,
	})
	server := httptest.NewServer(masterEcho)
	defer server.Close()
	defer func() {
		if master := getActiveClusterMaster(); master != nil {
			master.Close()
		}
	}()

	agent, err := cluster.NewAgent(cluster.AgentConfig{
		MasterURL: server.URL,
		Token:     cluster.NewToken(slaveID, secret),
		Name:      "Demo LAN",
		NodeID:    "node-slave",
	}, slaveEcho)
	require.NoError(t, err)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	agent.Start(ctx)
	defer agent.Stop()

	remoteID := cluster.GlobalDeviceID(slaveID, "d-demo")
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		if master := getActiveClusterMaster(); master != nil {
			for _, dev := range master.RemoteDevices("demo") {
				if dev.ID == remoteID {
					goto ready
				}
			}
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatal("demo device was not aggregated")
ready:

	resp, err := http.Get(server.URL + "/api/v1/devices?platform=demo")
	require.NoError(t, err)
	defer resp.Body.Close()
	var list struct {
		Data []APIDevice `json:"data"`
	}
	require.NoError(t, json.NewDecoder(resp.Body).Decode(&list))
	var found *APIDevice
	for i := range list.Data {
		if list.Data[i].ID == remoteID {
			found = &list.Data[i]
			break
		}
	}
	require.NotNil(t, found)
	assert.True(t, found.Remote)
	assert.Equal(t, "Demo LAN", found.SlaveName)

	client := newSessionTestHTTPClient(t)
	setup := func(req *http.Request) { req.AddCookie(nicknameCookie("cluster-test")) }
	sessionID := testAcquireHTTPSession(t, client, server.URL, remoteID, setup, "control")
	{
		req, err := http.NewRequest(http.MethodGet, server.URL+"/api/v1/devices/"+sessionID+"/screenshot", nil)
		require.NoError(t, err)
		req.AddCookie(nicknameCookie("cluster-test"))
		resp, err = client.Do(req)
		require.NoError(t, err)
	}
	defer resp.Body.Close()
	var screenshot struct {
		Data string `json:"data"`
	}
	require.NoError(t, json.NewDecoder(resp.Body).Decode(&screenshot))
	raw, err := base64.StdEncoding.DecodeString(screenshot.Data)
	require.NoError(t, err)
	_, err = png.Decode(bytes.NewReader(raw))
	require.NoError(t, err)

	{
		req, err := http.NewRequest(http.MethodPost, server.URL+"/api/v1/devices/"+sessionID+"/actions/tap", strings.NewReader(`{"x":10,"y":20}`))
		require.NoError(t, err)
		req.Header.Set("Content-Type", "application/json")
		req.AddCookie(nicknameCookie("cluster-test"))
		resp, err = client.Do(req)
		require.NoError(t, err)
		require.Equal(t, http.StatusOK, resp.StatusCode)
		var tap struct {
			Code int `json:"code"`
		}
		require.NoError(t, json.NewDecoder(resp.Body).Decode(&tap))
		assert.Equal(t, 0, tap.Code)
		resp.Body.Close()
	}

	wsURL := "ws" + strings.TrimPrefix(server.URL, "http") + "/stream/devices/" + sessionID + "/screen/frames"
	ws, wsResp, err := websocket.DefaultDialer.Dial(wsURL, sessionWebsocketCookie(t, client, wsURL))
	if wsResp != nil {
		defer wsResp.Body.Close()
	}
	require.NoError(t, err)
	defer ws.Close()
	_, frame, err := ws.ReadMessage()
	require.NoError(t, err)
	assert.NotEmpty(t, frame)

	cancel()
	waitForCondition(t, 5*time.Second, func() bool {
		master := getActiveClusterMaster()
		if master == nil {
			return false
		}
		for _, dev := range master.RemoteDevices("demo") {
			if dev.ID == remoteID {
				return !dev.SlaveOnline
			}
		}
		return false
	})
	resp, err = http.Get(server.URL + "/api/v1/devices?platform=demo")
	require.NoError(t, err)
	defer resp.Body.Close()
	require.NoError(t, json.NewDecoder(resp.Body).Decode(&list))
	found = nil
	for i := range list.Data {
		if list.Data[i].ID == remoteID {
			found = &list.Data[i]
			break
		}
	}
	require.NotNil(t, found)
	assert.False(t, found.SlaveOnline)
	assert.True(t, found.Disabled)
}

// TestRemoteConnectSurvivesSlavePresence reproduces a slave that runs its own
// presence manager. The master's internal /connect call has no caller cookie of
// its own, so without trusting cluster traffic the slave sees a different user
// and used to refuse the connect as a misleading 404.
func TestRemoteConnectSurvivesSlavePresence(t *testing.T) {
	useTempConfig(t)
	useSyntheticDevices(t)

	const (
		slaveID = "presenceslave"
		secret  = "presence-secret" // pragma: allowlist secret
		localID = "a-presence"
	)
	store := newClusterStore()
	require.NoError(t, store.SaveSlave(cluster.SlaveRecord{
		ID:        slaveID,
		Name:      "Presence LAN",
		TokenHash: cluster.HashSecret(secret),
		CreatedAt: time.Now(),
	}))

	masterEcho := CreateEchoServerWithConfig(ServerConfig{
		NodeID:            "node-master",
		Audience:          AudienceServer,
		DisablePluginAuth: true,
	})
	server := httptest.NewServer(masterEcho)
	defer server.Close()
	defer func() {
		if master := getActiveClusterMaster(); master != nil {
			master.Close()
		}
	}()

	globalID := cluster.GlobalDeviceID(slaveID, localID)
	t.Cleanup(func() { presenceManagerInstance.ReleaseDevice(globalID) })
	t.Cleanup(func() { presenceManagerInstance.ReleaseDevice(localID) })

	slaveEcho := echo.New()
	slaveEcho.Use(identityMiddleware())
	slaveEcho.Use(sessionMiddleware())
	readOnlyStates := make(chan bool, 4)
	slaveEcho.GET("/api/v1/devices/:device_id/window/size", func(c echo.Context) error {
		return c.JSON(http.StatusOK, map[string]any{
			"code": 0, "message": "ok",
			"data": map[string]any{"width": 100, "height": 200},
		})
	})
	slaveEcho.GET("/api/v1/devices/:device_id/connect", func(c echo.Context) error {
		return c.JSON(http.StatusOK, map[string]any{
			"code": 0, "message": "ok",
			"data": map[string]any{"type": "tcp", "transport": "adb", "endpoint": "127.0.0.1:5555"},
		})
	})
	slaveEcho.GET("/stream/devices/:device_id/screen/frames", func(c echo.Context) error {
		readOnlyStates <- StreamReadOnly(c.Request().Context())
		return c.JSON(http.StatusOK, map[string]any{"code": 0, "message": "ok", "data": map[string]any{}})
	})

	agent, err := cluster.NewAgent(cluster.AgentConfig{
		MasterURL: server.URL,
		Token:     cluster.NewToken(slaveID, secret),
		Name:      "Presence LAN",
		NodeID:    "node-slave",
	}, slaveEcho)
	require.NoError(t, err)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	agent.Start(ctx)
	defer agent.Stop()

	const controllerUA = "Mozilla/5.0 (cluster test)"
	setup := func(req *http.Request) {
		req.Header.Set("User-Agent", controllerUA)
		req.AddCookie(nicknameCookie("cluster-test"))
	}
	var client *http.Client
	var sessionID string
	waitForCondition(t, 5*time.Second, func() bool {
		client = newSessionTestHTTPClient(t)
		sid, ok := tryAcquireHTTPSession(client, server.URL, globalID, setup, "control")
		if ok {
			sessionID = sid
		}
		return ok
	})
	getWithUA := func(path, userAgent string) *http.Response {
		path = strings.Replace(path, "/api/v1/devices/"+globalID+"/", "/api/v1/devices/"+sessionID+"/", 1)
		path = strings.Replace(path, "/stream/devices/"+globalID+"/", "/stream/devices/"+sessionID+"/", 1)
		req, err := http.NewRequest(http.MethodGet, server.URL+path, nil)
		require.NoError(t, err)
		req.Header.Set("User-Agent", userAgent)
		// The browser session already picked a nickname through the web UI.
		req.AddCookie(nicknameCookie("cluster-test"))
		resp, err := client.Do(req)
		require.NoError(t, err)
		return resp
	}
	get := func(path string) *http.Response {
		// A browser user agent differs from the internal Go client one; the
		// slave used to turn that difference into a second, read-only identity.
		return getWithUA(path, controllerUA)
	}

	waitForCondition(t, 5*time.Second, func() bool {
		resp := get("/api/v1/devices/" + globalID + "/window/size")
		defer resp.Body.Close()
		return resp.StatusCode == http.StatusOK
	})

	resp := get("/api/v1/devices/" + globalID + "/connect")
	defer resp.Body.Close()
	require.Equal(t, http.StatusOK, resp.StatusCode)

	var body struct {
		Code int `json:"code"`
		Data struct {
			Endpoint  string `json:"endpoint"`
			Transport string `json:"transport"`
		} `json:"data"`
	}
	require.NoError(t, json.NewDecoder(resp.Body).Decode(&body))
	assert.Equal(t, 0, body.Code)
	assert.Equal(t, "adb", body.Data.Transport)
	assert.NotEmpty(t, body.Data.Endpoint)

	// The controller keeps a writable stream.
	streamResp := get("/stream/devices/" + globalID + "/screen/frames")
	require.Equal(t, http.StatusOK, streamResp.StatusCode)
	_ = streamResp.Body.Close()
	assert.False(t, <-readOnlyStates, "the controller stream must stay writable")

	// An observer must stay read-only even though the slave skipped its own
	// presence check for the forwarded stream.
	observerClient := newSessionTestHTTPClient(t)
	observerSetup := func(req *http.Request) {
		req.Header.Set("User-Agent", "Mozilla/5.0 (observer test)")
		req.AddCookie(nicknameCookie("cluster-observer"))
	}
	observerSession := testAcquireHTTPSession(t, observerClient, server.URL, globalID, observerSetup, "readonly")
	observerReq, err := http.NewRequest(http.MethodGet, server.URL+"/stream/devices/"+observerSession+"/screen/frames", nil)
	require.NoError(t, err)
	observerReq.Header.Set("User-Agent", "Mozilla/5.0 (observer test)")
	observerReq.AddCookie(nicknameCookie("cluster-observer"))
	streamResp, err = observerClient.Do(observerReq)
	require.NoError(t, err)
	require.Equal(t, http.StatusOK, streamResp.StatusCode)
	_ = streamResp.Body.Close()
	assert.True(t, <-readOnlyStates, "an observer stream must stay read-only")
}

// TestForwardedReadOnlySurvivesDisabledSlavePresence covers a direct-mode
// slave that turned presence off, which the docs recommend for single-user
// servers. The forwarded mode header must still keep the master's observers
// read-only even though the slave tracks no sessions of its own.
func TestForwardedReadOnlySurvivesDisabledSlavePresence(t *testing.T) {
	useTempConfig(t)
	cfg := getAccessConfig()
	cfg.Presence.Enabled = false
	if _, err := setAccessConfig(cfg); err != nil {
		t.Fatalf("save config: %v", err)
	}

	const (
		slaveID = "readonlyslave"
		secret  = "readonly-secret" // pragma: allowlist secret
	)
	store := newClusterStore()
	require.NoError(t, store.SaveSlave(cluster.SlaveRecord{
		ID:        slaveID,
		Name:      "Readonly LAN",
		TokenHash: cluster.HashSecret(secret),
		CreatedAt: time.Now(),
	}))

	master := cluster.NewMaster(store, cluster.MasterConfig{NodeID: "node-master"})
	defer master.Close()
	masterEcho := echo.New()
	master.RegisterRoutes(masterEcho, nil)
	masterEcho.Use(func(next echo.HandlerFunc) echo.HandlerFunc {
		return func(c echo.Context) error {
			ctx := cluster.WithPresenceReadOnly(c.Request().Context(), true)
			c.SetRequest(c.Request().WithContext(ctx))
			return next(c)
		}
	})
	masterEcho.Use(master.DeviceRouteMiddleware())
	masterEcho.GET("/stream/devices/:device_id/screen/frames", func(c echo.Context) error {
		return c.NoContent(http.StatusInternalServerError)
	})
	server := httptest.NewServer(masterEcho)
	defer server.Close()

	slaveEcho := echo.New()
	slaveEcho.Use(sessionMiddleware())
	readOnlyStates := make(chan bool, 1)
	slaveEcho.GET("/stream/devices/:device_id/screen/frames", func(c echo.Context) error {
		readOnlyStates <- StreamReadOnly(c.Request().Context())
		return c.JSON(http.StatusOK, map[string]any{"code": 0, "message": "ok", "data": map[string]any{}})
	})

	agent, err := cluster.NewAgent(cluster.AgentConfig{
		MasterURL: server.URL,
		Token:     cluster.NewToken(slaveID, secret),
		Name:      "Readonly LAN",
		NodeID:    "node-slave",
	}, slaveEcho)
	require.NoError(t, err)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	agent.Start(ctx)
	defer agent.Stop()

	globalID := cluster.GlobalDeviceID(slaveID, "a-readonly")
	streamURL := server.URL + "/stream/devices/" + globalID + "/screen/frames"
	var resp *http.Response
	waitForCondition(t, 5*time.Second, func() bool {
		var err error
		resp, err = http.Get(streamURL)
		if err != nil {
			return false
		}
		if resp.StatusCode != http.StatusOK {
			_ = resp.Body.Close()
			return false
		}
		return true
	})
	defer resp.Body.Close()

	select {
	case readOnly := <-readOnlyStates:
		assert.True(t, readOnly, "a forwarded observer stream must stay read-only with slave presence disabled")
	case <-time.After(2 * time.Second):
		t.Fatal("the slave stream handler was not called")
	}
}

// TestRemoteStreamClosesWhenPresenceReleased makes sure a remote screen stream
// is attached to the master's presence session: releasing or taking over that
// session must close the already-open tunnel connection, otherwise the old
// observer could keep sending input.
func TestRemoteStreamClosesWhenPresenceReleased(t *testing.T) {
	useTempConfig(t)

	const (
		slaveID = "kickslave"
		secret  = "kick-secret" // pragma: allowlist secret
		localID = "a-kick"
	)
	store := newClusterStore()
	require.NoError(t, store.SaveSlave(cluster.SlaveRecord{
		ID:        slaveID,
		Name:      "Kick LAN",
		TokenHash: cluster.HashSecret(secret),
		CreatedAt: time.Now(),
	}))

	masterEcho := CreateEchoServerWithConfig(ServerConfig{
		NodeID:            "node-master",
		Audience:          AudienceServer,
		DisablePluginAuth: true,
	})
	server := httptest.NewServer(masterEcho)
	defer server.Close()
	defer func() {
		if master := getActiveClusterMaster(); master != nil {
			master.Close()
		}
	}()

	slaveEcho := echo.New()
	slaveEcho.GET("/api/v1/cluster/devices", func(c echo.Context) error {
		return c.JSON(http.StatusOK, map[string]any{
			"code": 0,
			"data": cluster.Snapshot{Devices: []cluster.Device{{
				ID:       localID,
				Platform: "demo",
				Props:    map[string]any{"serial": "demo", "model": "Kick Demo"},
			}}},
		})
	})
	upgrader := websocket.Upgrader{CheckOrigin: func(*http.Request) bool { return true }}
	connected := make(chan struct{}, 1)
	slaveEcho.GET("/stream/devices/:device_id/screen/frames", func(c echo.Context) error {
		ws, err := upgrader.Upgrade(c.Response(), c.Request(), nil)
		if err != nil {
			return err
		}
		defer ws.Close()
		connected <- struct{}{}
		for {
			if _, _, err := ws.NextReader(); err != nil {
				return nil
			}
		}
	})

	agent, err := cluster.NewAgent(cluster.AgentConfig{
		MasterURL: server.URL,
		Token:     cluster.NewToken(slaveID, secret),
		Name:      "Kick LAN",
		NodeID:    "node-slave",
	}, slaveEcho)
	require.NoError(t, err)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	agent.Start(ctx)
	defer agent.Stop()

	globalID := cluster.GlobalDeviceID(slaveID, localID)
	t.Cleanup(func() { presenceManagerInstance.ReleaseDevice(globalID) })
	waitForCondition(t, 5*time.Second, func() bool {
		master := getActiveClusterMaster()
		if master == nil {
			return false
		}
		for _, dev := range master.RemoteDevices("demo") {
			if dev.ID == globalID {
				return true
			}
		}
		return false
	})

	client := newSessionTestHTTPClient(t)
	sessionID := testAcquireHTTPSession(t, client, server.URL, globalID, func(req *http.Request) {
		req.AddCookie(nicknameCookie("kick-test"))
	}, "control")
	wsURL := "ws" + strings.TrimPrefix(server.URL, "http") + "/stream/devices/" + sessionID + "/screen/frames"
	ws, wsResp, err := websocket.DefaultDialer.Dial(wsURL, sessionWebsocketCookie(t, client, wsURL))
	if wsResp != nil {
		defer wsResp.Body.Close()
	}
	require.NoError(t, err)
	defer ws.Close()

	select {
	case <-connected:
	case <-time.After(2 * time.Second):
		t.Fatal("the slave stream was not opened")
	}

	presenceManagerInstance.ReleaseDevice(globalID)
	_ = ws.SetReadDeadline(time.Now().Add(3 * time.Second))
	_, _, err = ws.ReadMessage()
	require.Error(t, err, "releasing the presence session must close the remote stream")
	var netErr net.Error
	if errors.As(err, &netErr) && netErr.Timeout() {
		t.Fatal("the remote stream stayed open until the read deadline")
	}
}

// TestClusterOfflineDeviceCannotBeAcquired keeps the cached device of a stopped
// slave from accepting new presence sessions. The master keeps the snapshot so
// the device list can still show it as offline, but it must not be acquirable.
func TestClusterOfflineDeviceCannotBeAcquired(t *testing.T) {
	useTempConfig(t)

	const (
		slaveID         = "offlineslave"
		secret          = "offline-secret" // pragma: allowlist secret
		localID         = "d-demo"
		disabledLocalID = "d-disabled"
	)
	store := newClusterStore()
	require.NoError(t, store.SaveSlave(cluster.SlaveRecord{
		ID:        slaveID,
		Name:      "Offline LAN",
		TokenHash: cluster.HashSecret(secret),
		CreatedAt: time.Now(),
	}))

	masterEcho := CreateEchoServerWithConfig(ServerConfig{
		NodeID:            "node-master",
		Audience:          AudienceServer,
		DisablePluginAuth: true,
	})
	server := httptest.NewServer(masterEcho)
	defer server.Close()
	defer func() {
		if master := getActiveClusterMaster(); master != nil {
			master.Close()
		}
	}()

	slaveEcho := echo.New()
	slaveEcho.GET("/api/v1/cluster/devices", func(c echo.Context) error {
		return c.JSON(http.StatusOK, map[string]any{
			"code": 0,
			"data": cluster.Snapshot{Devices: []cluster.Device{
				{
					ID:       localID,
					Platform: "demo",
					Props:    map[string]any{"serial": "demo", "model": "Offline Demo"},
				},
				{
					ID:       disabledLocalID,
					Platform: "demo",
					Props:    map[string]any{"serial": "disabled", "model": "Disabled Demo"},
					Disabled: true,
				},
			}},
		})
	})
	slaveEcho.GET("/api/v1/devices/"+localID, func(c echo.Context) error {
		return c.JSON(http.StatusOK, map[string]any{
			"code": 0,
			"data": map[string]any{
				"platform": "demo",
				"id":       localID,
				"props":    map[string]any{"serial": "demo", "model": "Offline Demo"},
			},
		})
	})

	agent, err := cluster.NewAgent(cluster.AgentConfig{
		MasterURL: server.URL,
		Token:     cluster.NewToken(slaveID, secret),
		Name:      "Offline LAN",
		NodeID:    "node-slave",
	}, slaveEcho)
	require.NoError(t, err)
	ctx, cancel := context.WithCancel(context.Background())
	agent.Start(ctx)
	defer func() {
		cancel()
		agent.Stop()
	}()

	globalID := cluster.GlobalDeviceID(slaveID, localID)
	disabledGlobalID := cluster.GlobalDeviceID(slaveID, disabledLocalID)
	t.Cleanup(func() {
		presenceManagerInstance.ReleaseDevice(globalID)
		presenceManagerInstance.ReleaseDevice(disabledGlobalID)
	})

	waitForCondition(t, 5*time.Second, func() bool {
		master := getActiveClusterMaster()
		if master == nil {
			return false
		}
		for _, dev := range master.RemoteDevices("demo") {
			if dev.ID == globalID {
				return dev.SlaveOnline
			}
		}
		return false
	})

	putPresence := func(deviceID, ua string) (int, string) {
		t.Helper()
		req, err := http.NewRequest(http.MethodPut, server.URL+"/api/v1/devices/"+deviceID+"/presence", strings.NewReader(`{"mode":"control"}`))
		require.NoError(t, err)
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("User-Agent", ua)
		req.AddCookie(nicknameCookie("cluster-test"))
		resp, err := http.DefaultClient.Do(req)
		require.NoError(t, err)
		defer resp.Body.Close()
		body, err := io.ReadAll(resp.Body)
		require.NoError(t, err)
		return resp.StatusCode, string(body)
	}

	// A connected device still acquires normally. Keep this session open: the
	// offline callback must release it instead of waiting for the idle timeout.
	code, body := putPresence(globalID, "offline-online")
	require.Equal(t, http.StatusOK, code, body)
	if _, ok := presenceManagerInstance.Snapshot(nil, "")[globalID]; !ok {
		t.Fatal("an online slave device should keep its presence session")
	}

	available := listDevicesByPlatform(context.Background(), []device.DeviceType{device.Demo})
	assert.Contains(t, available["demo"], globalID, "an online slave device must be listed")

	// A device that the reachable slave marks disabled is not acquirable either.
	code, body = putPresence(disabledGlobalID, "disabled-online")
	require.Equal(t, http.StatusNotFound, code, body)
	assert.Contains(t, body, "device_not_found")
	assert.NotContains(t, available["demo"], disabledGlobalID, "a disabled slave device must not be listed")

	cancel()
	waitForCondition(t, 5*time.Second, func() bool {
		master := getActiveClusterMaster()
		if master == nil {
			return false
		}
		for _, dev := range master.RemoteDevices("demo") {
			if dev.ID == globalID {
				return !dev.SlaveOnline
			}
		}
		return false
	})

	if _, ok := presenceManagerInstance.Snapshot(nil, "")[globalID]; ok {
		t.Fatal("an offline slave device must release its existing presence session")
	}

	code, body = putPresence(globalID, "offline-online")
	require.Equal(t, http.StatusNotFound, code, body)
	assert.Contains(t, body, "device_not_found")
	if _, ok := presenceManagerInstance.Snapshot(nil, "")[globalID]; ok {
		t.Fatal("an offline slave device must not keep a new presence session")
	}
	code, body = putPresence(globalID, "offline-after-stop")
	require.Equal(t, http.StatusNotFound, code, body)
	assert.Contains(t, body, "device_not_found")
	available = listDevicesByPlatform(context.Background(), []device.DeviceType{device.Demo})
	assert.NotContains(t, available["demo"], globalID, "an offline slave device must not be listed")

	// Opening the device page must fail the same way instead of acquiring a
	// session and leaving the proxy to report a misleading error.
	getReq, err := http.NewRequest(http.MethodGet, server.URL+"/api/v1/devices/"+globalID, nil)
	require.NoError(t, err)
	getReq.Header.Set("User-Agent", "offline-after-stop")
	getResp, err := http.DefaultClient.Do(getReq)
	require.NoError(t, err)
	defer getResp.Body.Close()
	assert.Equal(t, http.StatusNotFound, getResp.StatusCode)
}
