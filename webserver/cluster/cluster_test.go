package cluster

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/gorilla/websocket"
	"github.com/hashicorp/yamux"
	"github.com/labstack/echo/v4"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/uiautodev/uiautodev/webserver/device"
)

type memoryStore struct {
	mu      sync.Mutex
	records map[string]SlaveRecord
}

func newMemoryStore() *memoryStore {
	return &memoryStore{records: make(map[string]SlaveRecord)}
}

func (s *memoryStore) ListSlaves() ([]SlaveRecord, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([]SlaveRecord, 0, len(s.records))
	for _, record := range s.records {
		out = append(out, record)
	}
	return out, nil
}

func (s *memoryStore) GetSlave(id string) (SlaveRecord, bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	record, ok := s.records[id]
	return record, ok, nil
}

func (s *memoryStore) SaveSlave(record SlaveRecord) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.records[record.ID] = record
	return nil
}

func (s *memoryStore) DeleteSlave(id string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	delete(s.records, id)
	return nil
}

func TestNormalizeMasterURL(t *testing.T) {
	got, err := NormalizeMasterURL("https://master.example.com")
	require.NoError(t, err)
	assert.Equal(t, "wss://master.example.com/api/v1/cluster/connect", got)

	got, err = NormalizeMasterURL("http://10.0.0.10:33299/")
	require.NoError(t, err)
	assert.Equal(t, "ws://10.0.0.10:33299/api/v1/cluster/connect", got)

	for _, invalid := range []string{
		"",
		"ftp://master.example.com",
		"https://master.example.com/api/v1/cluster/connect",
		"https://master.example.com?x=1",
		"https://master.example.com#frag",
	} {
		_, err := NormalizeMasterURL(invalid)
		assert.Error(t, err, invalid)
	}
}

func TestParseTokenAndGlobalID(t *testing.T) {
	token := NewToken("7f3a9c21", "abc")
	assert.Equal(t, "u-7f3a9c21-abc", token)
	id, secret, err := ParseToken(token)
	require.NoError(t, err)
	assert.Equal(t, "7f3a9c21", id)
	assert.Equal(t, "abc", secret)

	id, secret, err = ParseToken("uia-7f3a9c21-abc")
	require.NoError(t, err)
	assert.Equal(t, "7f3a9c21", id)
	assert.Equal(t, "abc", secret)

	_, _, err = ParseToken("bad-token")
	assert.Error(t, err)

	global := GlobalDeviceID("7f3a9c21", "a-SERIAL")
	assert.Equal(t, "r-7f3a9c21-a-SERIAL", global)
	slave, local, ok := ParseGlobalDeviceID(global)
	require.True(t, ok)
	assert.Equal(t, "7f3a9c21", slave)
	assert.Equal(t, "a-SERIAL", local)

	_, _, ok = ParseGlobalDeviceID("a-SERIAL")
	assert.False(t, ok)
}

func TestDefaultSlaveName(t *testing.T) {
	name := DefaultSlaveName("abc")
	assert.NotEmpty(t, name)
}

func TestGeneratedTokenLength(t *testing.T) {
	id, err := GenerateSlaveID()
	require.NoError(t, err)
	assert.Len(t, id, 4)

	secret, err := GenerateSecret()
	require.NoError(t, err)
	assert.Len(t, secret, 20)

	assert.Len(t, NewToken(id, secret), 27)
}

func waitFor(t *testing.T, timeout time.Duration, check func() bool) {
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

func TestTunnelDeviceProxyAndRemoteDevice(t *testing.T) {
	const (
		slaveID = "7f3a9c21"
		secret  = "test-secret" // pragma: allowlist secret
		localID = "a-test"
	)
	store := newMemoryStore()
	require.NoError(t, store.SaveSlave(SlaveRecord{
		ID:        slaveID,
		Name:      "test-slave",
		TokenHash: HashSecret(secret),
		CreatedAt: time.Now(),
	}))

	master := NewMaster(store, MasterConfig{
		Version: "test",
		Relay:   ADBRelayConfig{Bind: "127.0.0.1", PortRange: [2]int{0, 0}},
	})
	defer master.Close()

	masterEcho := echo.New()
	master.RegisterRoutes(masterEcho, nil)
	masterEcho.GET("/api/v1/devices/:device_id/window/size", func(c echo.Context) error {
		return c.JSON(http.StatusOK, map[string]any{"code": 0, "message": "ok", "data": map[string]int{"width": 1, "height": 1}})
	})
	masterEcho.GET("/stream/devices/:device_id/screen/frames", func(c echo.Context) error {
		return c.NoContent(http.StatusNotImplemented)
	})
	masterEcho.Use(master.DeviceRouteMiddleware())
	masterServer := httptest.NewServer(masterEcho)
	defer masterServer.Close()

	slaveHandler := http.NewServeMux()
	slaveHandler.HandleFunc("/api/v1/cluster/devices", func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{
			"code":    0,
			"message": "ok",
			"data": Snapshot{
				Devices: []Device{{
					ID:       localID,
					Platform: "android",
					Props:    map[string]any{"serial": "test"},
				}},
			},
		})
	})
	slaveHandler.HandleFunc("/api/v1/devices/"+localID, func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{
			"code": 0,
			"data": map[string]any{
				"platform": "android",
				"id":       localID,
				"props":    map[string]any{"serial": "test"},
			},
		})
	})
	slaveHandler.HandleFunc("/api/v1/devices/"+localID+"/window/size", func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{"code": 0, "data": map[string]int{"width": 1080, "height": 1920}})
	})
	slaveHandler.HandleFunc("/api/v1/devices/"+localID+"/actions/tap", func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{"code": 0, "message": "ok"})
	})
	var forwardedURL string
	// An old style slave answers the canonical POST with 405 and exposes only
	// the legacy path, so the master must retry on method-not-allowed too.
	slaveHandler.HandleFunc("/api/v1/devices/"+localID+"/actions/open-url", func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusMethodNotAllowed)
		_, _ = w.Write([]byte(`{"code":405,"message":"Method Not Allowed"}`))
	})
	slaveHandler.HandleFunc("/api/v1/devices/"+localID+"/actions/open_url", func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			URL string `json:"url"`
		}
		_ = json.NewDecoder(r.Body).Decode(&body)
		forwardedURL = body.URL
		_ = json.NewEncoder(w).Encode(map[string]any{"code": 0, "message": "ok"})
	})
	slaveHandler.HandleFunc("/api/v1/devices/"+localID+"/uitree", func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{
			"code": 0,
			"data": device.Node{ID: "n-1", TagName: "node"},
		})
	})
	slaveHandler.HandleFunc("/stream/devices/"+localID+"/screen/frames", func(w http.ResponseWriter, r *http.Request) {
		conn, err := (&websocket.Upgrader{CheckOrigin: func(*http.Request) bool { return true }}).Upgrade(w, r, nil)
		if err != nil {
			return
		}
		defer conn.Close()
		_ = conn.WriteMessage(websocket.BinaryMessage, []byte("frame"))
	})
	slaveAgent, err := NewAgent(AgentConfig{
		MasterURL: masterServer.URL,
		Token:     NewToken(slaveID, secret),
		Name:      "test-slave",
	}, slaveHandler)
	require.NoError(t, err)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	slaveAgent.Start(ctx)
	defer slaveAgent.Stop()

	waitFor(t, 5*time.Second, func() bool {
		return master.currentSession(slaveID, SessionControl) != nil
	})
	waitFor(t, 5*time.Second, func() bool {
		_, ok := master.Device(GlobalDeviceID(slaveID, localID))
		return ok
	})

	remote, ok := master.ResolveDevice(GlobalDeviceID(slaveID, localID))
	require.True(t, ok)
	w, h, err := remote.GetScreenSize()
	require.NoError(t, err)
	assert.Equal(t, 1080, w)
	assert.Equal(t, 1920, h)

	require.NoError(t, remote.Tap(10, 20))
	opener, ok := remote.(device.OpenURLDevice)
	require.True(t, ok, "remote device must implement OpenURLDevice")
	require.NoError(t, opener.OpenURL("https://example.com/a?x=1&y=2"))
	assert.Equal(t, "https://example.com/a?x=1&y=2", forwardedURL)

	tree, err := remote.GetUITree()
	require.NoError(t, err)
	assert.Equal(t, "node", tree.TagName)
	assert.Equal(t, "android", remote.Info().Platform)

	// REST proxy through the master.
	resp, err := http.Get(masterServer.URL + "/api/v1/devices/" + GlobalDeviceID(slaveID, localID) + "/window/size")
	require.NoError(t, err)
	defer resp.Body.Close()
	body, _ := io.ReadAll(resp.Body)
	require.Equal(t, http.StatusOK, resp.StatusCode)
	assert.Contains(t, string(body), "1080")

	// WebSocket proxy through the master.
	wsURL := "ws" + strings.TrimPrefix(masterServer.URL, "http") + "/stream/devices/" + GlobalDeviceID(slaveID, localID) + "/screen/frames"
	wsConn, wsResp, err := websocket.DefaultDialer.Dial(wsURL, nil)
	if wsResp != nil {
		defer wsResp.Body.Close()
	}
	require.NoError(t, err)
	defer wsConn.Close()
	_, message, err := wsConn.ReadMessage()
	require.NoError(t, err)
	assert.Equal(t, "frame", string(message))
}

func TestRawStreamOverTunnel(t *testing.T) {
	const (
		slaveID = "rawslave"
		secret  = "raw-secret" // pragma: allowlist secret
	)
	store := newMemoryStore()
	require.NoError(t, store.SaveSlave(SlaveRecord{
		ID:        slaveID,
		Name:      "raw-slave",
		TokenHash: HashSecret(secret),
		CreatedAt: time.Now(),
	}))
	master := NewMaster(store, MasterConfig{Version: "test", Relay: ADBRelayConfig{Bind: "127.0.0.1"}})
	defer master.Close()

	masterEcho := echo.New()
	master.RegisterRoutes(masterEcho, nil)
	masterServer := httptest.NewServer(masterEcho)
	defer masterServer.Close()

	// A TCP echo server reachable from the slave handler (same process).
	echoListener, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	defer echoListener.Close()
	go func() {
		for {
			conn, err := echoListener.Accept()
			if err != nil {
				return
			}
			go func(conn net.Conn) {
				defer conn.Close()
				_, _ = io.Copy(conn, conn)
			}(conn)
		}
	}()

	slaveHandler := http.NewServeMux()
	slaveHandler.HandleFunc("/api/v1/cluster/devices", func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{"code": 0, "data": Snapshot{}})
	})
	agent, err := NewAgent(AgentConfig{
		MasterURL: masterServer.URL,
		Token:     NewToken(slaveID, secret),
		Name:      "raw-slave",
	}, slaveHandler)
	require.NoError(t, err)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	agent.Start(ctx)
	defer agent.Stop()

	waitFor(t, 5*time.Second, func() bool {
		return master.currentSession(slaveID, SessionControl) != nil
	})

	host, portText, err := net.SplitHostPort(echoListener.Addr().String())
	require.NoError(t, err)
	port, err := strconv.Atoi(portText)
	require.NoError(t, err)
	stream, err := openRawStream(master.currentSession(slaveID, SessionControl), RawTarget{Host: host, Port: port})
	require.NoError(t, err)
	defer stream.Close()

	_, err = stream.Write([]byte("ping"))
	require.NoError(t, err)
	buf := make([]byte, 4)
	_, err = io.ReadFull(stream, buf)
	require.NoError(t, err)
	assert.Equal(t, "ping", string(buf))
}

func TestADBRelay(t *testing.T) {
	const (
		slaveID = "adbslave"
		secret  = "adb-secret" // pragma: allowlist secret
		localID = "a-test"
	)
	store := newMemoryStore()
	require.NoError(t, store.SaveSlave(SlaveRecord{
		ID:        slaveID,
		Name:      "adb-slave",
		TokenHash: HashSecret(secret),
		CreatedAt: time.Now(),
	}))
	master := NewMaster(store, MasterConfig{
		Version: "test",
		Relay:   ADBRelayConfig{Bind: "127.0.0.1", AllowSameIPOnly: true},
	})
	defer master.Close()

	masterEcho := echo.New()
	master.RegisterRoutes(masterEcho, nil)
	masterEcho.GET("/api/v1/devices/:device_id/connect", func(c echo.Context) error {
		return c.NoContent(http.StatusNotImplemented)
	})
	masterEcho.DELETE("/api/v1/devices/:device_id/connect", func(c echo.Context) error {
		// The middleware releases the slave endpoint and then delegates the
		// response to the host's handler, which also drops presence sessions.
		return c.NoContent(http.StatusOK)
	})
	masterEcho.Use(master.DeviceRouteMiddleware())
	masterServer := httptest.NewServer(masterEcho)
	defer masterServer.Close()

	// Fake adbkit endpoint on the slave side.
	adbListener, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	defer adbListener.Close()
	go func() {
		for {
			conn, err := adbListener.Accept()
			if err != nil {
				return
			}
			go func(conn net.Conn) {
				defer conn.Close()
				_, _ = io.Copy(conn, conn)
			}(conn)
		}
	}()

	var releases atomic.Int32
	slaveHandler := http.NewServeMux()
	slaveHandler.HandleFunc("/api/v1/cluster/devices", func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{
			"code": 0,
			"data": Snapshot{Devices: []Device{{ID: localID, Platform: "android"}}},
		})
	})
	slaveHandler.HandleFunc("/api/v1/devices/"+localID+"/connect", func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodDelete {
			releases.Add(1)
			_ = json.NewEncoder(w).Encode(map[string]any{"code": 0})
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{
			"code": 0,
			"data": map[string]any{
				"type":      "tcp",
				"transport": "adb",
				"endpoint":  adbListener.Addr().String(),
			},
		})
	})
	agent, err := NewAgent(AgentConfig{
		MasterURL: masterServer.URL,
		Token:     NewToken(slaveID, secret),
		Name:      "adb-slave",
	}, slaveHandler)
	require.NoError(t, err)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	agent.Start(ctx)
	defer agent.Stop()

	waitFor(t, 5*time.Second, func() bool {
		return master.currentSession(slaveID, SessionControl) != nil
	})

	resp, err := http.Get(masterServer.URL + "/api/v1/devices/" + GlobalDeviceID(slaveID, localID) + "/connect")
	require.NoError(t, err)
	defer resp.Body.Close()
	require.Equal(t, http.StatusOK, resp.StatusCode)
	var envelope struct {
		Code int `json:"code"`
		Data struct {
			Endpoint  string `json:"endpoint"`
			Transport string `json:"transport"`
		} `json:"data"`
	}
	require.NoError(t, json.NewDecoder(resp.Body).Decode(&envelope))
	require.Equal(t, 0, envelope.Code)
	require.NotEmpty(t, envelope.Data.Endpoint)
	require.Equal(t, "adb", envelope.Data.Transport)

	relayConn, err := net.DialTimeout("tcp", envelope.Data.Endpoint, 5*time.Second)
	require.NoError(t, err)
	defer relayConn.Close()
	_, err = relayConn.Write([]byte("adb!"))
	require.NoError(t, err)
	buf := make([]byte, 4)
	_, err = io.ReadFull(relayConn, buf)
	require.NoError(t, err)
	assert.Equal(t, "adb!", string(buf))

	const concurrent = 3
	errs := make(chan error, concurrent)
	var wg sync.WaitGroup
	for i := 0; i < concurrent; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			conn, err := net.DialTimeout("tcp", envelope.Data.Endpoint, 5*time.Second)
			if err != nil {
				errs <- err
				return
			}
			defer conn.Close()
			_ = conn.SetDeadline(time.Now().Add(5 * time.Second))
			payload := fmt.Sprintf("adb-%d", i)
			if _, err := conn.Write([]byte(payload)); err != nil {
				errs <- err
				return
			}
			got := make([]byte, len(payload))
			if _, err := io.ReadFull(conn, got); err != nil {
				errs <- err
				return
			}
			if string(got) != payload {
				errs <- fmt.Errorf("got %q, want %q", got, payload)
			}
		}(i)
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		require.NoError(t, err)
	}

	deviceID := GlobalDeviceID(slaveID, localID)
	req, err := http.NewRequest(http.MethodDelete, masterServer.URL+"/api/v1/devices/"+deviceID+"/connect", nil)
	require.NoError(t, err)
	delResp, err := http.DefaultClient.Do(req)
	require.NoError(t, err)
	defer delResp.Body.Close()
	require.Equal(t, http.StatusOK, delResp.StatusCode)
	waitFor(t, 5*time.Second, func() bool { return releases.Load() == 1 })
	master.relays.mu.Lock()
	_, relayExists := master.relays.relays[deviceID]
	master.relays.mu.Unlock()
	assert.False(t, relayExists)

	resp, err = http.Get(masterServer.URL + "/api/v1/devices/" + deviceID + "/connect")
	require.NoError(t, err)
	require.Equal(t, http.StatusOK, resp.StatusCode)
	_ = resp.Body.Close()

	cancel()
	waitFor(t, 5*time.Second, func() bool {
		return master.currentSession(slaveID, SessionControl) == nil
	})
	waitFor(t, 5*time.Second, func() bool {
		master.relays.mu.Lock()
		defer master.relays.mu.Unlock()
		return len(master.relays.relays) == 0
	})
}

func TestTokenRotationAndDuplicateSession(t *testing.T) {
	const (
		slaveID = "rotateslave"
		secret  = "rotate-secret" // pragma: allowlist secret
	)
	store := newMemoryStore()
	require.NoError(t, store.SaveSlave(SlaveRecord{
		ID:        slaveID,
		Name:      "rotate-slave",
		TokenHash: HashSecret(secret),
		CreatedAt: time.Now(),
	}))
	master := NewMaster(store, MasterConfig{Version: "test", Relay: ADBRelayConfig{Bind: "127.0.0.1"}})
	defer master.Close()

	e := echo.New()
	master.RegisterRoutes(e, nil)
	server := httptest.NewServer(e)
	defer server.Close()

	handler := http.NewServeMux()
	handler.HandleFunc("/api/v1/cluster/devices", func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{"code": 0, "data": Snapshot{}})
	})
	newAgent := func(token string) *Agent {
		agent, err := NewAgent(AgentConfig{
			MasterURL: server.URL,
			Token:     token,
			Name:      "rotate-slave",
		}, handler)
		require.NoError(t, err)
		agent.Start(context.Background())
		return agent
	}

	token := NewToken(slaveID, secret)
	agent1 := newAgent(token)
	defer agent1.Stop()
	waitFor(t, 5*time.Second, func() bool { return master.currentSession(slaveID, SessionControl) != nil })
	first := master.currentSession(slaveID, SessionControl)

	agent2 := newAgent(token)
	defer agent2.Stop()
	waitFor(t, 5*time.Second, func() bool {
		current := master.currentSession(slaveID, SessionControl)
		return current != nil && current != first
	})

	tokenReq, err := http.NewRequest(http.MethodPut, server.URL+"/api/v1/cluster/slaves/"+slaveID+"/token", nil)
	require.NoError(t, err)
	tokenReq.Header.Set("Content-Type", "application/json")
	resp, err := http.DefaultClient.Do(tokenReq)
	require.NoError(t, err)
	defer resp.Body.Close()
	require.Equal(t, http.StatusOK, resp.StatusCode)
	var rotated struct {
		Data struct {
			Token string `json:"token"`
		} `json:"data"`
	}
	require.NoError(t, json.NewDecoder(resp.Body).Decode(&rotated))
	require.NotEmpty(t, rotated.Data.Token)
	assert.NotEqual(t, token, rotated.Data.Token)

	waitFor(t, 5*time.Second, func() bool {
		return master.currentSession(slaveID, SessionControl) == nil
	})

	agent3 := newAgent(rotated.Data.Token)
	defer agent3.Stop()
	waitFor(t, 5*time.Second, func() bool {
		return master.currentSession(slaveID, SessionControl) != nil
	})
}

func TestNormalizeSlaveAddr(t *testing.T) {
	cases := map[string]string{
		"":                  "",
		":33299":            "127.0.0.1:33299",
		"0.0.0.0:33299":     "127.0.0.1:33299",
		"[::]:33299":        "127.0.0.1:33299",
		"localhost:33299":   "localhost:33299",
		"127.0.0.1:33299":   "127.0.0.1:33299",
		"192.168.1.2:33299": "192.168.1.2:33299",
	}
	for input, want := range cases {
		got, err := NormalizeSlaveAddr(input)
		require.NoError(t, err, input)
		assert.Equal(t, want, got, input)
	}
	_, err := NormalizeSlaveAddr("33299")
	assert.Error(t, err)
}

func TestConnectRejectsInvalidAndDisabledTokens(t *testing.T) {
	const (
		slaveID  = "authslave"
		secret   = "auth-secret" // pragma: allowlist secret
		disabled = "disabledslave"
	)
	store := newMemoryStore()
	require.NoError(t, store.SaveSlave(SlaveRecord{
		ID:        slaveID,
		Name:      "auth-slave",
		TokenHash: HashSecret(secret),
		CreatedAt: time.Now(),
	}))
	require.NoError(t, store.SaveSlave(SlaveRecord{
		ID:        disabled,
		Name:      "disabled-slave",
		TokenHash: HashSecret("disabled-secret"),
		Disabled:  true,
		CreatedAt: time.Now(),
	}))
	master := NewMaster(store, MasterConfig{Version: "test", Relay: ADBRelayConfig{Bind: "127.0.0.1"}})
	defer master.Close()

	e := echo.New()
	master.RegisterRoutes(e, nil)
	server := httptest.NewServer(e)
	defer server.Close()

	wsURL := "ws" + strings.TrimPrefix(server.URL, "http") + ConnectPath
	dial := func(token string) (int, error) {
		headers := http.Header{}
		if token != "" {
			headers.Set("Authorization", "Bearer "+token)
		}
		conn, resp, err := websocket.DefaultDialer.Dial(wsURL, headers)
		if resp != nil {
			defer resp.Body.Close()
			return resp.StatusCode, err
		}
		if conn != nil {
			_ = conn.Close()
		}
		return 0, err
	}

	for _, token := range []string{"", "bad-token", NewToken(slaveID, "wrong"), NewToken("unknown", "x")} {
		status, err := dial(token)
		require.Error(t, err, token)
		assert.Equal(t, http.StatusUnauthorized, status, token)
	}

	status, err := dial(NewToken(disabled, "disabled-secret"))
	require.Error(t, err)
	assert.Equal(t, http.StatusForbidden, status)
}

func TestRelayAccessControlAndExpiry(t *testing.T) {
	sameIP := DefaultADBRelayConfig()
	sameIP.AllowSameIPOnly = true
	manager := newRelayManager(&Master{}, sameIP)
	defer manager.Close()

	r := &relay{manager: manager, allowedIP: net.ParseIP("10.1.2.3")}
	assert.True(t, r.allowed(&net.TCPAddr{IP: net.ParseIP("10.1.2.3")}))
	assert.False(t, r.allowed(&net.TCPAddr{IP: net.ParseIP("10.1.2.4")}))

	cidrCfg := DefaultADBRelayConfig()
	cidrCfg.AllowSameIPOnly = false
	cidrCfg.AllowedCIDRs = []string{"192.168.0.0/16"}
	nets, err := parseCIDRs(cidrCfg.AllowedCIDRs)
	require.NoError(t, err)
	cidrManager := newRelayManager(&Master{}, cidrCfg)
	defer cidrManager.Close()
	cidrRelay := &relay{manager: cidrManager, allowedNets: nets}
	assert.True(t, cidrRelay.allowed(&net.TCPAddr{IP: net.ParseIP("192.168.1.9")}))
	assert.False(t, cidrRelay.allowed(&net.TCPAddr{IP: net.ParseIP("8.8.8.8")}))

	expiring := DefaultADBRelayConfig()
	expiring.Bind = "127.0.0.1"
	expiring.PortRange = [2]int{0, 0}
	expiring.TTL = Duration(20 * time.Millisecond)
	expiring.IdleTimeout = Duration(20 * time.Millisecond)
	expiringManager := newRelayManager(&Master{}, expiring)
	defer expiringManager.Close()
	lease, err := expiringManager.GetOrCreate("d-expire", "s", "l", "127.0.0.1:1", nil, false)
	require.NoError(t, err)
	assert.False(t, lease.expired(time.Now()))
	time.Sleep(50 * time.Millisecond)
	assert.True(t, lease.expired(time.Now()))
}

func TestRelayPortExhaustionReleasesSlaveEndpoint(t *testing.T) {
	const (
		slaveID = "exhaustslave"
		secret  = "exhaust-secret" // pragma: allowlist secret
		localID = "d-demo"
	)
	blocker, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	defer blocker.Close()
	_, portText, err := net.SplitHostPort(blocker.Addr().String())
	require.NoError(t, err)
	port, err := strconv.Atoi(portText)
	require.NoError(t, err)

	store := newMemoryStore()
	require.NoError(t, store.SaveSlave(SlaveRecord{
		ID:        slaveID,
		Name:      "exhaust-slave",
		TokenHash: HashSecret(secret),
		CreatedAt: time.Now(),
	}))
	master := NewMaster(store, MasterConfig{
		Version: "test",
		Relay:   ADBRelayConfig{Bind: "127.0.0.1", PortRange: [2]int{port, port}},
	})
	defer master.Close()

	e := echo.New()
	master.RegisterRoutes(e, nil)
	e.GET("/api/v1/devices/:device_id/connect", func(c echo.Context) error {
		return c.NoContent(http.StatusNotImplemented)
	})
	e.DELETE("/api/v1/devices/:device_id/connect", func(c echo.Context) error {
		return c.NoContent(http.StatusNotImplemented)
	})
	e.Use(master.DeviceRouteMiddleware())
	server := httptest.NewServer(e)
	defer server.Close()

	var releases atomic.Int32
	handler := http.NewServeMux()
	handler.HandleFunc("/api/v1/cluster/devices", func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{
			"code": 0,
			"data": Snapshot{Devices: []Device{{ID: localID, Platform: "demo"}}},
		})
	})
	handler.HandleFunc("/api/v1/devices/"+localID+"/connect", func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodDelete {
			releases.Add(1)
		}
		_ = json.NewEncoder(w).Encode(map[string]any{
			"code": 0,
			"data": map[string]any{"type": "tcp", "transport": "adb", "endpoint": "127.0.0.1:12345"},
		})
	})
	agent, err := NewAgent(AgentConfig{
		MasterURL: server.URL,
		Token:     NewToken(slaveID, secret),
		Name:      "exhaust-slave",
	}, handler)
	require.NoError(t, err)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	agent.Start(ctx)
	defer agent.Stop()
	waitFor(t, 5*time.Second, func() bool {
		return master.currentSession(slaveID, SessionControl) != nil
	})

	resp, err := http.Get(server.URL + "/api/v1/devices/" + GlobalDeviceID(slaveID, localID) + "/connect")
	require.NoError(t, err)
	defer resp.Body.Close()
	assert.Equal(t, http.StatusServiceUnavailable, resp.StatusCode)
	waitFor(t, 5*time.Second, func() bool { return releases.Load() == 1 })
}

func TestAgentReconnectsAfterMasterRestart(t *testing.T) {
	const (
		slaveID = "restartslave"
		secret  = "restart-secret" // pragma: allowlist secret
	)
	store := newMemoryStore()
	require.NoError(t, store.SaveSlave(SlaveRecord{
		ID:        slaveID,
		Name:      "restart-slave",
		TokenHash: HashSecret(secret),
		CreatedAt: time.Now(),
	}))
	master := NewMaster(store, MasterConfig{Version: "test", Relay: ADBRelayConfig{Bind: "127.0.0.1"}})
	defer master.Close()

	e := echo.New()
	master.RegisterRoutes(e, nil)
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	server := &http.Server{Handler: e}
	go func() { _ = server.Serve(listener) }()
	addr := listener.Addr().String()

	handler := http.NewServeMux()
	handler.HandleFunc("/api/v1/cluster/devices", func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{"code": 0, "data": Snapshot{}})
	})
	agent, err := NewAgent(AgentConfig{
		MasterURL: "http://" + addr,
		Token:     NewToken(slaveID, secret),
		Name:      "restart-slave",
	}, handler)
	require.NoError(t, err)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	agent.Start(ctx)
	defer agent.Stop()

	waitFor(t, 5*time.Second, func() bool {
		return master.currentSession(slaveID, SessionControl) != nil
	})

	master.Close()
	_ = server.Close()

	listener2, err := net.Listen("tcp", addr)
	require.NoError(t, err)
	restarted := NewMaster(store, MasterConfig{Version: "test", Relay: ADBRelayConfig{Bind: "127.0.0.1"}})
	defer restarted.Close()
	restartedEcho := echo.New()
	restarted.RegisterRoutes(restartedEcho, nil)
	server2 := &http.Server{Handler: restartedEcho}
	go func() { _ = server2.Serve(listener2) }()
	defer server2.Close()

	waitFor(t, 10*time.Second, func() bool {
		return restarted.currentSession(slaveID, SessionControl) != nil
	})
}

func TestRenameOnlineSlaveOverridesReportedName(t *testing.T) {
	const (
		slaveID = "renameslave"
		secret  = "rename-secret" // pragma: allowlist secret
	)
	store := newMemoryStore()
	require.NoError(t, store.SaveSlave(SlaveRecord{
		ID:        slaveID,
		Name:      "Office",
		TokenHash: HashSecret(secret),
		CreatedAt: time.Now(),
	}))
	master := NewMaster(store, MasterConfig{Version: "test", Relay: ADBRelayConfig{Bind: "127.0.0.1"}})
	defer master.Close()

	e := echo.New()
	master.RegisterRoutes(e, nil)
	server := httptest.NewServer(e)
	defer server.Close()

	handler := http.NewServeMux()
	handler.HandleFunc("/api/v1/cluster/devices", func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{"code": 0, "data": Snapshot{}})
	})
	agent, err := NewAgent(AgentConfig{
		MasterURL: server.URL,
		Token:     NewToken(slaveID, secret),
		Name:      "reported-hostname",
	}, handler)
	require.NoError(t, err)
	agent.Start(context.Background())
	t.Cleanup(agent.Stop)
	waitFor(t, 5*time.Second, func() bool {
		return master.currentSession(slaveID, SessionControl) != nil
	})

	list := func() string {
		resp, err := http.Get(server.URL + "/api/v1/cluster/slaves")
		require.NoError(t, err)
		defer resp.Body.Close()
		var body struct {
			Data []SlaveView `json:"data"`
		}
		require.NoError(t, json.NewDecoder(resp.Body).Decode(&body))
		require.Len(t, body.Data, 1)
		return body.Data[0].Name
	}
	assert.Equal(t, "Office", list())

	req, err := http.NewRequest(
		http.MethodPatch,
		server.URL+"/api/v1/cluster/slaves/"+slaveID,
		strings.NewReader(`{"name":" Lab "}`),
	)
	require.NoError(t, err)
	req.Header.Set(echo.HeaderContentType, echo.MIMEApplicationJSON)
	resp, err := http.DefaultClient.Do(req)
	require.NoError(t, err)
	defer resp.Body.Close()
	require.Equal(t, http.StatusOK, resp.StatusCode)
	var renamed struct {
		Data SlaveView `json:"data"`
	}
	require.NoError(t, json.NewDecoder(resp.Body).Decode(&renamed))
	assert.Equal(t, "Lab", renamed.Data.Name)
	assert.Equal(t, "Lab", list())

	agent.Stop()
	waitFor(t, 5*time.Second, func() bool {
		return master.currentSession(slaveID, SessionControl) == nil
	})
	reconnected, err := NewAgent(AgentConfig{
		MasterURL: server.URL,
		Token:     NewToken(slaveID, secret),
		Name:      "reported-hostname",
	}, handler)
	require.NoError(t, err)
	reconnected.Start(context.Background())
	defer reconnected.Stop()
	waitFor(t, 5*time.Second, func() bool {
		return master.currentSession(slaveID, SessionControl) != nil
	})
	assert.Equal(t, "Lab", list())
}

func TestAttachUsesLatestStoredRecord(t *testing.T) {
	store := newMemoryStore()
	require.NoError(t, store.SaveSlave(SlaveRecord{
		ID:        "attachslave",
		Name:      "New Name",
		CreatedAt: time.Now(),
	}))
	master := NewMaster(store, MasterConfig{Version: "test", Relay: ADBRelayConfig{Bind: "127.0.0.1"}})

	stale := SlaveRecord{ID: "attachslave", Name: "Old Name"}
	master.attach(stale, Hello{Name: "reported-hostname"}, SessionControl, new(yamux.Session), "")

	record, ok, err := store.GetSlave("attachslave")
	require.NoError(t, err)
	require.True(t, ok)
	assert.Equal(t, "New Name", master.view(record).Name)
}

func TestSlaveNameMustBeUnique(t *testing.T) {
	store := newMemoryStore()
	master := NewMaster(store, MasterConfig{Version: "test", Relay: ADBRelayConfig{Bind: "127.0.0.1"}})
	defer master.Close()

	e := echo.New()
	master.RegisterRoutes(e, nil)
	server := httptest.NewServer(e)
	defer server.Close()

	create := func(name string) *http.Response {
		body := strings.NewReader(fmt.Sprintf(`{"name":%q}`, name))
		resp, err := http.Post(server.URL+"/api/v1/cluster/slaves", "application/json", body)
		require.NoError(t, err)
		return resp
	}

	resp := create("office")
	require.Equal(t, http.StatusOK, resp.StatusCode)
	resp.Body.Close()

	resp = create("office")
	require.Equal(t, http.StatusConflict, resp.StatusCode)
	resp.Body.Close()

	resp = create(" OFFICE ")
	require.Equal(t, http.StatusConflict, resp.StatusCode)
	resp.Body.Close()

	resp = create("lab")
	require.Equal(t, http.StatusOK, resp.StatusCode)
	var created struct {
		Data struct {
			Slave SlaveView `json:"slave"`
		} `json:"data"`
	}
	require.NoError(t, json.NewDecoder(resp.Body).Decode(&created))
	resp.Body.Close()
	require.NotEmpty(t, created.Data.Slave.ID)

	rename := func(name string) *http.Response {
		req, err := http.NewRequest(http.MethodPatch, server.URL+"/api/v1/cluster/slaves/"+created.Data.Slave.ID, strings.NewReader(fmt.Sprintf(`{"name":%q}`, name)))
		require.NoError(t, err)
		req.Header.Set(echo.HeaderContentType, echo.MIMEApplicationJSON)
		resp, err := http.DefaultClient.Do(req)
		require.NoError(t, err)
		return resp
	}

	resp = rename("office")
	require.Equal(t, http.StatusConflict, resp.StatusCode)
	resp.Body.Close()

	resp = rename("lab-2")
	require.Equal(t, http.StatusOK, resp.StatusCode)
	resp.Body.Close()

	resp = rename("lab-2")
	require.Equal(t, http.StatusOK, resp.StatusCode)
	resp.Body.Close()
}

type offlineNotification struct {
	slaveID   string
	deviceIDs []string
}

func TestSlaveOfflineCallbackOnLastDetach(t *testing.T) {
	notifications := make(chan offlineNotification, 2)
	master := NewMaster(newMemoryStore(), MasterConfig{
		Relay: ADBRelayConfig{Bind: "127.0.0.1", PortRange: [2]int{0, 0}},
		OnSlaveOffline: func(slaveID string, deviceIDs []string) {
			notifications <- offlineNotification{slaveID: slaveID, deviceIDs: deviceIDs}
		},
	})
	defer master.Close()

	require.NotNil(t, master.ensureState(SlaveRecord{ID: "s1", Name: "Slave 1", CreatedAt: time.Now()}))
	master.mu.Lock()
	state := master.slaves["s1"]
	state.snapshot = Snapshot{Devices: []Device{
		{ID: "d-1", Platform: "demo"},
		{ID: "r-nested-d-2", Platform: "demo"},
	}}
	control := new(yamux.Session)
	media := new(yamux.Session)
	state.sessions[SessionControl] = control
	state.sessions[SessionMedia] = media
	master.mu.Unlock()

	// Closing one of the two sessions leaves the slave online.
	master.detach("s1", SessionControl, control)
	select {
	case got := <-notifications:
		t.Fatalf("unexpected offline notification while media session is open: %+v", got)
	default:
	}

	// The last detach reports the cached devices with their global IDs.
	master.detach("s1", SessionMedia, media)
	select {
	case got := <-notifications:
		assert.Equal(t, "s1", got.slaveID)
		assert.ElementsMatch(t, []string{
			GlobalDeviceID("s1", "d-1"),
			GlobalDeviceID("s1", "r-nested-d-2"),
		}, got.deviceIDs)
	case <-time.After(time.Second):
		t.Fatal("last detach did not notify the offline callback")
	}
}

func TestDirectSlaveOfflineCallback(t *testing.T) {
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	url := "http://" + listener.Addr().String()
	require.NoError(t, listener.Close())

	notifications := make(chan offlineNotification, 2)
	master := NewMaster(newMemoryStore(), MasterConfig{
		Relay: ADBRelayConfig{Bind: "127.0.0.1", PortRange: [2]int{0, 0}},
		OnSlaveOffline: func(slaveID string, deviceIDs []string) {
			notifications <- offlineNotification{slaveID: slaveID, deviceIDs: deviceIDs}
		},
	})
	defer master.Close()

	record := SlaveRecord{
		ID:        "direct1",
		Name:      "Direct 1",
		Mode:      SlaveModeDirect,
		Direct:    &DirectConfig{URL: url},
		CreatedAt: time.Now(),
	}
	require.NotNil(t, master.ensureState(record))
	master.mu.Lock()
	state := master.slaves["direct1"]
	state.directOnline = true
	state.snapshot = Snapshot{Devices: []Device{{ID: "d-direct", Platform: "demo"}}}
	master.mu.Unlock()

	master.refreshSnapshot("direct1")
	select {
	case got := <-notifications:
		assert.Equal(t, "direct1", got.slaveID)
		assert.Equal(t, []string{GlobalDeviceID("direct1", "d-direct")}, got.deviceIDs)
	case <-time.After(time.Second):
		t.Fatal("failed direct refresh did not notify the offline callback")
	}

	// A slave that is already offline must not notify again on every poll.
	master.refreshSnapshot("direct1")
	select {
	case got := <-notifications:
		t.Fatalf("unexpected duplicate offline notification: %+v", got)
	default:
	}
}

func TestLegacyPushSnapshotNormalizesMyTDevice(t *testing.T) {
	const (
		slaveID = "legacymyt"
		secret  = "legacy-myt-secret" // pragma: allowlist secret
		localID = "m-192.168.10.200:cloud1"
	)
	store := newMemoryStore()
	require.NoError(t, store.SaveSlave(SlaveRecord{
		ID:        slaveID,
		Name:      "legacy-myt",
		TokenHash: HashSecret(secret),
		CreatedAt: time.Now(),
	}))
	master := NewMaster(store, MasterConfig{
		Version: "test",
		Relay:   ADBRelayConfig{Bind: "127.0.0.1", PortRange: [2]int{0, 0}},
	})
	defer master.Close()

	e := echo.New()
	master.RegisterRoutes(e, nil)
	e.GET("/api/v1/devices/:device_id/connect", func(c echo.Context) error {
		return c.NoContent(http.StatusNotImplemented)
	})
	e.Use(master.DeviceRouteMiddleware())
	server := httptest.NewServer(e)
	defer server.Close()

	handler := http.NewServeMux()
	handler.HandleFunc("/api/v1/cluster/devices", func(w http.ResponseWriter, r *http.Request) {
		// Legacy push slave: MYT devices still report platform "myt" and have
		// no device_type field.
		_ = json.NewEncoder(w).Encode(map[string]any{
			"code": 0,
			"data": Snapshot{Devices: []Device{{
				ID:       localID,
				Platform: "myt",
				Props:    map[string]any{"serial": "MYT-1"},
			}}},
		})
	})
	handler.HandleFunc("/api/v1/devices/"+localID+"/connect", func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{
			"code": 0,
			"data": map[string]any{
				"type":      "tcp",
				"transport": "adb",
				"endpoint":  "192.168.10.200:30200",
			},
		})
	})
	agent, err := NewAgent(AgentConfig{
		MasterURL: server.URL,
		Token:     NewToken(slaveID, secret),
		Name:      "legacy-myt",
	}, handler)
	require.NoError(t, err)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	agent.Start(ctx)
	defer agent.Stop()

	globalID := GlobalDeviceID(slaveID, localID)
	waitFor(t, 5*time.Second, func() bool {
		_, ok := master.Device(globalID)
		return ok
	})

	dev, ok := master.Device(globalID)
	require.True(t, ok)
	assert.Equal(t, "android", dev.Platform)
	assert.Equal(t, device.DeviceKindMyT, dev.DeviceType)

	remoteDevices := master.RemoteDevices("")
	require.Len(t, remoteDevices, 1)
	assert.Equal(t, "android", remoteDevices[0].Platform)
	assert.Equal(t, device.DeviceKindMyT, remoteDevices[0].DeviceType)

	// MYT devices proxy the slave's direct connect endpoint unchanged instead
	// of building an ADB relay on the master.
	resp, err := http.Get(server.URL + "/api/v1/devices/" + globalID + "/connect")
	require.NoError(t, err)
	defer resp.Body.Close()
	require.Equal(t, http.StatusOK, resp.StatusCode)
	var envelope struct {
		Code int `json:"code"`
		Data struct {
			Endpoint  string `json:"endpoint"`
			Transport string `json:"transport"`
		} `json:"data"`
	}
	require.NoError(t, json.NewDecoder(resp.Body).Decode(&envelope))
	assert.Equal(t, 0, envelope.Code)
	assert.Equal(t, "192.168.10.200:30200", envelope.Data.Endpoint)
	assert.Equal(t, "adb", envelope.Data.Transport)
}

func TestDeviceUnavailableUsesCachedSnapshot(t *testing.T) {
	master := NewMaster(newMemoryStore(), MasterConfig{Relay: ADBRelayConfig{Bind: "127.0.0.1", PortRange: [2]int{0, 0}}})
	defer master.Close()

	record := SlaveRecord{
		ID:        "s1",
		Name:      "Slave 1",
		Mode:      SlaveModeDirect,
		Direct:    &DirectConfig{URL: "http://127.0.0.1:1"},
		CreatedAt: time.Now(),
	}
	require.NotNil(t, master.ensureState(record))
	master.mu.Lock()
	state := master.slaves["s1"]
	state.directOnline = true
	state.snapshot = Snapshot{Devices: []Device{
		{ID: "d-ok", Platform: "demo"},
		{ID: "d-disabled", Platform: "demo", Disabled: true},
	}}
	master.mu.Unlock()

	onlineID := GlobalDeviceID("s1", "d-ok")
	disabledID := GlobalDeviceID("s1", "d-disabled")
	assert.False(t, master.DeviceUnavailable(onlineID))
	assert.True(t, master.DeviceUnavailable(disabledID))
	assert.False(t, master.DeviceUnavailable("a-local"))

	master.mu.Lock()
	state.directOnline = false
	master.mu.Unlock()
	assert.True(t, master.DeviceUnavailable(onlineID))

	// A device whose slave was deleted can no longer be reached either.
	master.closeSlave("s1")
	assert.True(t, master.DeviceUnavailable(onlineID))
}

func TestIOSSlaveConnectPreservesTransport(t *testing.T) {
	for _, tc := range []struct {
		name      string
		transport string
	}{
		{"wda", "wda"},
		{"devicekit", "devicekit"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			const localID = "i-test"
			slaveID := "iosslave" + tc.name
			secret := "ios-secret-" + tc.name // pragma: allowlist secret
			store := newMemoryStore()
			require.NoError(t, store.SaveSlave(SlaveRecord{
				ID:        slaveID,
				Name:      "ios-slave",
				TokenHash: HashSecret(secret),
				CreatedAt: time.Now(),
			}))
			master := NewMaster(store, MasterConfig{
				Version: "test",
				Relay:   ADBRelayConfig{Bind: "127.0.0.1", AllowSameIPOnly: true},
			})
			defer master.Close()

			masterEcho := echo.New()
			master.RegisterRoutes(masterEcho, nil)
			masterEcho.GET("/api/v1/devices/:device_id/connect", func(c echo.Context) error {
				return c.NoContent(http.StatusNotImplemented)
			})
			masterEcho.DELETE("/api/v1/devices/:device_id/connect", func(c echo.Context) error {
				return c.NoContent(http.StatusOK)
			})
			masterEcho.Use(master.DeviceRouteMiddleware())
			masterServer := httptest.NewServer(masterEcho)
			defer masterServer.Close()

			slaveHandler := http.NewServeMux()
			slaveHandler.HandleFunc("/api/v1/cluster/devices", func(w http.ResponseWriter, r *http.Request) {
				_ = json.NewEncoder(w).Encode(map[string]any{
					"code": 0,
					"data": Snapshot{Devices: []Device{{ID: localID, Platform: "ios"}}},
				})
			})
			slaveHandler.HandleFunc("/api/v1/devices/"+localID+"/connect", func(w http.ResponseWriter, r *http.Request) {
				if r.Method == http.MethodDelete {
					_ = json.NewEncoder(w).Encode(map[string]any{"code": 0})
					return
				}
				_ = json.NewEncoder(w).Encode(map[string]any{
					"code": 0,
					"data": map[string]any{
						"type":      "tcp",
						"transport": tc.transport,
						"endpoint":  "127.0.0.1:51234",
					},
				})
			})
			agent, err := NewAgent(AgentConfig{
				MasterURL: masterServer.URL,
				Token:     NewToken(slaveID, secret),
				Name:      "ios-slave",
			}, slaveHandler)
			require.NoError(t, err)
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			agent.Start(ctx)
			defer agent.Stop()

			waitFor(t, 5*time.Second, func() bool {
				return master.currentSession(slaveID, SessionControl) != nil
			})

			resp, err := http.Get(masterServer.URL + "/api/v1/devices/" + GlobalDeviceID(slaveID, localID) + "/connect")
			require.NoError(t, err)
			defer resp.Body.Close()
			require.Equal(t, http.StatusOK, resp.StatusCode)
			var envelope struct {
				Code int `json:"code"`
				Data struct {
					Type      string `json:"type"`
					Transport string `json:"transport"`
					Endpoint  string `json:"endpoint"`
				} `json:"data"`
			}
			require.NoError(t, json.NewDecoder(resp.Body).Decode(&envelope))
			require.Equal(t, 0, envelope.Code)
			assert.Equal(t, "tcp", envelope.Data.Type)
			assert.Equal(t, tc.transport, envelope.Data.Transport)
			assert.NotEmpty(t, envelope.Data.Endpoint)
			assert.NotEqual(t, "127.0.0.1:51234", envelope.Data.Endpoint, "master must expose its own relay port")
		})
	}
}
