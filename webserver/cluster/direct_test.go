package cluster

import (
	"context"
	"encoding/json"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strconv"
	"sync/atomic"
	"testing"
	"time"

	"github.com/labstack/echo/v4"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/uiautodev/uiautodev/webserver/device"
)

func TestNormalizeDirectURL(t *testing.T) {
	got, err := NormalizeDirectURL("https://slave.example.com:33299/")
	require.NoError(t, err)
	assert.Equal(t, "https://slave.example.com:33299", got)

	got, err = NormalizeDirectURL("http://10.0.0.10:33299")
	require.NoError(t, err)
	assert.Equal(t, "http://10.0.0.10:33299", got)

	for _, invalid := range []string{
		"",
		"ftp://slave.example.com",
		"https://slave.example.com/api",
		"https://slave.example.com?x=1",
		"https://user:pass@slave.example.com",
	} {
		_, err := NormalizeDirectURL(invalid)
		assert.Error(t, err, invalid)
	}
}

func directTestServer(t *testing.T, adbPort int, username, password string) *httptest.Server {
	t.Helper()
	authorized := func(w http.ResponseWriter, r *http.Request) bool {
		user, pass, ok := r.BasicAuth()
		if !ok || user != username || pass != password {
			w.Header().Set("WWW-Authenticate", `Basic realm="test"`)
			w.WriteHeader(http.StatusUnauthorized)
			return false
		}
		return true
	}
	writeData := func(w http.ResponseWriter, data any) {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"code":    0,
			"message": "ok",
			"data":    data,
		})
	}

	mux := http.NewServeMux()
	mux.HandleFunc("/api/v1/server/config", func(w http.ResponseWriter, r *http.Request) {
		if !authorized(w, r) {
			return
		}
		writeData(w, map[string]any{"version": "test"})
	})
	mux.HandleFunc("/api/v1/devices", func(w http.ResponseWriter, r *http.Request) {
		if !authorized(w, r) {
			return
		}
		if r.URL.Query().Get("platform") == "demo" {
			writeData(w, []map[string]any{{
				"platform": "demo",
				"id":       "d-demo",
				"props":    map[string]any{"serial": "demo", "model": "Direct Demo"},
			}})
			return
		}
		writeData(w, []any{})
	})
	mux.HandleFunc("/api/v1/devices/d-demo", func(w http.ResponseWriter, r *http.Request) {
		if !authorized(w, r) {
			return
		}
		writeData(w, map[string]any{
			"platform": "demo",
			"id":       "d-demo",
			"props":    map[string]any{"serial": "demo", "model": "Direct Demo"},
		})
	})
	mux.HandleFunc("/api/v1/devices/d-demo/shell", func(w http.ResponseWriter, r *http.Request) {
		if !authorized(w, r) {
			return
		}
		writeData(w, map[string]any{"output": "direct-shell-ok"})
	})
	mux.HandleFunc("/api/v1/devices/d-demo/connect", func(w http.ResponseWriter, r *http.Request) {
		if !authorized(w, r) {
			return
		}
		if r.Method == http.MethodDelete {
			writeData(w, nil)
			return
		}
		writeData(w, map[string]any{
			"type":      "tcp",
			"transport": "adb",
			"endpoint":  net.JoinHostPort("127.0.0.1", strconv.Itoa(adbPort)),
		})
	})
	return httptest.NewServer(mux)
}

func TestDirectRecordRejectsPushConnect(t *testing.T) {
	store := newMemoryStore()
	require.NoError(t, store.SaveSlave(SlaveRecord{
		ID:   "cdir",
		Name: "Direct",
		Mode: SlaveModeDirect,
		Direct: &DirectConfig{
			URL:      "http://127.0.0.1:33299",
			Username: "user",
			Password: "pass",
		},
		CreatedAt: time.Now(),
	}))
	master := NewMaster(store, MasterConfig{Relay: ADBRelayConfig{Bind: "127.0.0.1", PortRange: [2]int{0, 0}}})
	defer master.Close()

	e := echo.New()
	req := httptest.NewRequest(http.MethodGet, ConnectPath, nil)
	req.Header.Set(echo.HeaderAuthorization, "Bearer u-cdir-secret")
	rec := httptest.NewRecorder()
	c := e.NewContext(req, rec)
	require.NoError(t, master.ConnectHandler()(c))
	assert.Equal(t, http.StatusForbidden, rec.Code)
}

func TestDirectSlaveConnectAndRelay(t *testing.T) {
	adbListener, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	defer adbListener.Close()
	adbPort := adbListener.Addr().(*net.TCPAddr).Port
	go func() {
		for {
			conn, err := adbListener.Accept()
			if err != nil {
				return
			}
			go func(c net.Conn) {
				defer c.Close()
				_, _ = io.Copy(c, c)
			}(conn)
		}
	}()

	slaveServer := directTestServer(t, adbPort, "user", "pass")
	defer slaveServer.Close()

	store := newMemoryStore()
	require.NoError(t, store.SaveSlave(SlaveRecord{
		ID:   "cdir",
		Name: "Direct Demo",
		Mode: SlaveModeDirect,
		Direct: &DirectConfig{
			URL:      slaveServer.URL,
			Username: "user",
			Password: "pass",
		},
		CreatedAt: time.Now(),
	}))
	master := NewMaster(store, MasterConfig{
		Relay: ADBRelayConfig{Bind: "127.0.0.1", PortRange: [2]int{0, 0}},
	})
	defer master.Close()

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	info, err := master.slaveConnect(ctx, "cdir", "d-demo")
	require.NoError(t, err)
	assert.Equal(t, net.JoinHostPort("127.0.0.1", strconv.Itoa(adbPort)), info.Endpoint)
	assert.Equal(t, "adb", info.Transport)

	r, err := master.relays.GetOrCreate("r-cdir-d-demo", "cdir", "d-demo", info.Endpoint, net.ParseIP("127.0.0.1"), false)
	require.NoError(t, err)
	defer master.relays.CloseDevice(r.deviceID)

	relayAddr := net.JoinHostPort("127.0.0.1", strconv.Itoa(r.port))
	conn, err := net.DialTimeout("tcp", relayAddr, 5*time.Second)
	require.NoError(t, err)
	defer conn.Close()
	_, err = conn.Write([]byte("hello-direct"))
	require.NoError(t, err)
	buf := make([]byte, len("hello-direct"))
	require.NoError(t, conn.SetReadDeadline(time.Now().Add(5*time.Second)))
	_, err = io.ReadFull(conn, buf)
	require.NoError(t, err)
	assert.Equal(t, "hello-direct", string(buf))
}

func TestRelayTTLSliding(t *testing.T) {
	adbListener, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	defer adbListener.Close()
	adbPort := adbListener.Addr().(*net.TCPAddr).Port

	slaveServer := directTestServer(t, adbPort, "user", "pass")
	defer slaveServer.Close()

	store := newMemoryStore()
	require.NoError(t, store.SaveSlave(SlaveRecord{
		ID:   "cdir",
		Name: "Direct Demo",
		Mode: SlaveModeDirect,
		Direct: &DirectConfig{
			URL:      slaveServer.URL,
			Username: "user",
			Password: "pass",
		},
		CreatedAt: time.Now(),
	}))
	master := NewMaster(store, MasterConfig{
		Relay: ADBRelayConfig{
			Bind:        "127.0.0.1",
			PortRange:   [2]int{0, 0},
			TTL:         Duration(time.Hour),
			IdleTimeout: Duration(time.Hour),
		},
	})
	defer master.Close()

	connectInfo, err := master.slaveConnect(context.Background(), "cdir", "d-demo")
	require.NoError(t, err)
	r, err := master.relays.GetOrCreate("r-cdir-d-demo", "cdir", "d-demo", connectInfo.Endpoint, net.ParseIP("127.0.0.1"), false)
	require.NoError(t, err)
	defer master.relays.CloseDevice(r.deviceID)

	r.mu.Lock()
	r.expiresAt = time.Now().Add(-time.Minute)
	r.mu.Unlock()

	before := time.Now()
	master.relays.refresh(r)

	r.mu.Lock()
	expiresAt := r.expiresAt
	r.mu.Unlock()
	assert.True(t, expiresAt.After(before), "refresh should extend the relay TTL")
}

func TestRelayIdleIgnoresActiveConnections(t *testing.T) {
	manager := &relayManager{cfg: ADBRelayConfig{
		TTL:         Duration(time.Hour),
		IdleTimeout: Duration(time.Minute),
	}}
	r := &relay{
		manager:     manager,
		expiresAt:   time.Now().Add(time.Hour),
		lastActive:  time.Now().Add(-time.Hour),
		activeConns: 1,
	}
	assert.False(t, r.expired(time.Now()))

	r.activeConns = 0
	assert.True(t, r.expired(time.Now()))
}

// TestDirectInternalRequestsCarryPresenceMode covers master-initiated calls
// that bypass the reverse proxy: getJSON/slaveConnect and remoteDevice doJSON
// must also present the peer mode so a presence-enabled slave accepts them.
func TestDirectInternalRequestsCarryPresenceMode(t *testing.T) {
	type seenRequest struct {
		path, auth, mode string
	}
	seen := make(chan seenRequest, 8)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		seen <- seenRequest{
			path: r.URL.Path,
			auth: r.Header.Get("Authorization"),
			mode: r.Header.Get(PresenceModeHeader),
		}
		w.Header().Set("Content-Type", "application/json")
		data := any(map[string]any{})
		switch r.URL.Path {
		case "/api/v1/devices/a-1/connect":
			data = map[string]any{"type": "tcp", "transport": "adb", "endpoint": "127.0.0.1:5555"}
		case "/api/v1/devices/a-1/window/size":
			data = map[string]any{"width": 100, "height": 200}
		case "/api/v1/devices/a-1/screenshot":
			data = ""
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"code": 0, "message": "ok", "data": data})
	}))
	defer srv.Close()

	const token = "ua-direct-peer-token" // pragma: allowlist secret
	record := SlaveRecord{
		ID:        "cdir",
		Name:      "Direct",
		Mode:      SlaveModeDirect,
		Direct:    &DirectConfig{URL: srv.URL, Token: token},
		CreatedAt: time.Now(),
	}
	master := NewMaster(newMemoryStore(), MasterConfig{Version: "test"})
	defer master.Close()
	master.ensureState(record)

	info, err := master.slaveConnect(context.Background(), record.ID, "a-1")
	require.NoError(t, err)
	assert.Equal(t, "127.0.0.1:5555", info.Endpoint)

	dev := newRemoteDevice(master, record.ID, "a-1", GlobalDeviceID(record.ID, "a-1"))
	width, height, err := dev.GetScreenSize()
	require.NoError(t, err)
	assert.Equal(t, 100, width)
	assert.Equal(t, 200, height)

	// A read-only context is forwarded as readonly for master-initiated calls.
	req, err := master.newSlaveRequest(
		WithPresenceReadOnly(context.Background(), true),
		http.MethodGet, record.ID, "/api/v1/devices/a-1/screenshot", nil,
	)
	require.NoError(t, err)
	resp, err := master.newClient(record.ID, SessionControl).Do(req)
	require.NoError(t, err)
	_ = resp.Body.Close()

	got := map[string]seenRequest{}
	for i := 0; i < 3; i++ {
		select {
		case item := <-seen:
			got[item.path] = item
		case <-time.After(time.Second):
			t.Fatal("slave request was not recorded")
		}
	}
	connect := got["/api/v1/devices/a-1/connect"]
	assert.Equal(t, "Bearer "+token, connect.auth)
	assert.Equal(t, PresenceModeControl, connect.mode)

	size := got["/api/v1/devices/a-1/window/size"]
	assert.Equal(t, "Bearer "+token, size.auth)
	assert.Equal(t, PresenceModeControl, size.mode)

	screenshot := got["/api/v1/devices/a-1/screenshot"]
	assert.Equal(t, "Bearer "+token, screenshot.auth)
	assert.Equal(t, PresenceModeReadOnly, screenshot.mode)
}

func TestDirectSlaveDeduplicatesMyTFromAndroidAndMyTQueries(t *testing.T) {
	writeData := func(w http.ResponseWriter, data any) {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"code":    0,
			"message": "ok",
			"data":    data,
		})
	}
	mux := http.NewServeMux()
	var mytQueries atomic.Int32
	mux.HandleFunc("/api/v1/server/config", func(w http.ResponseWriter, r *http.Request) {
		writeData(w, map[string]any{"version": "test"})
	})
	mux.HandleFunc("/api/v1/devices", func(w http.ResponseWriter, r *http.Request) {
		platform := r.URL.Query().Get("platform")
		if platform == "myt" {
			mytQueries.Add(1)
		}
		// A legacy slave may return MYT devices for both the android and myt
		// filters; the master still queries myt as a fallback for old slaves.
		if platform == "android" || platform == "myt" {
			writeData(w, []map[string]any{{
				"platform": "myt",
				"id":       "m-127.0.0.1:cloud1",
				"props":    map[string]any{"serial": "MYT-Phone-1"},
			}})
			return
		}
		writeData(w, []any{})
	})
	srv := httptest.NewServer(mux)
	defer srv.Close()

	record := SlaveRecord{
		ID:        "cmyt",
		Name:      "MYT Slave",
		Mode:      SlaveModeDirect,
		Direct:    &DirectConfig{URL: srv.URL},
		CreatedAt: time.Now(),
	}
	master := NewMaster(newMemoryStore(), MasterConfig{NodeID: "node-a"})
	defer master.Close()
	master.ensureState(record)
	master.refreshSnapshot(record.ID)

	devices := master.RemoteDevices("")
	require.Len(t, devices, 1, "MYT device returned by both platform queries must not be duplicated")
	assert.Equal(t, GlobalDeviceID(record.ID, "m-127.0.0.1:cloud1"), devices[0].ID)
	assert.Equal(t, "android", devices[0].Platform)
	assert.Equal(t, device.DeviceKindMyT, devices[0].DeviceType)
	assert.Equal(t, int32(1), mytQueries.Load(), "legacy slaves without a node id still need the myt fallback query")
}

func TestDirectSlaveWithNodeIDSkipsLegacyMyTQuery(t *testing.T) {
	writeData := func(w http.ResponseWriter, data any) {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"code":    0,
			"message": "ok",
			"data":    data,
		})
	}
	mux := http.NewServeMux()
	var mytQueries atomic.Int32
	mux.HandleFunc("/api/v1/cluster/info", func(w http.ResponseWriter, r *http.Request) {
		writeData(w, map[string]any{"node_id": "node-b", "version": "test"})
	})
	mux.HandleFunc("/api/v1/cluster/devices", func(w http.ResponseWriter, r *http.Request) {
		http.NotFound(w, r)
	})
	mux.HandleFunc("/api/v1/devices", func(w http.ResponseWriter, r *http.Request) {
		platform := r.URL.Query().Get("platform")
		if platform == "myt" {
			mytQueries.Add(1)
		}
		if platform == "android" {
			writeData(w, []map[string]any{{
				"platform":    "android",
				"device_type": "myt",
				"id":          "m-127.0.0.1:cloud1",
				"props":       map[string]any{"serial": "MYT-Phone-1"},
			}})
			return
		}
		writeData(w, []any{})
	})
	srv := httptest.NewServer(mux)
	defer srv.Close()

	record := SlaveRecord{
		ID:        "cmodern",
		Name:      "Modern MYT Slave",
		Mode:      SlaveModeDirect,
		Direct:    &DirectConfig{URL: srv.URL},
		CreatedAt: time.Now(),
	}
	master := NewMaster(newMemoryStore(), MasterConfig{NodeID: "node-a"})
	defer master.Close()
	master.ensureState(record)
	master.refreshSnapshot(record.ID)

	devices := master.RemoteDevices("")
	require.Len(t, devices, 1)
	assert.Equal(t, GlobalDeviceID(record.ID, "m-127.0.0.1:cloud1"), devices[0].ID)
	assert.Equal(t, "android", devices[0].Platform)
	assert.Equal(t, device.DeviceKindMyT, devices[0].DeviceType)
	assert.Equal(t, int32(0), mytQueries.Load(), "slaves with a node id must not be polled with the removed myt platform")
}
