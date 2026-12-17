package webserver

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/uiautodev/uiautodev/webserver/cluster"
)

func newDirectSlaveServer(t *testing.T, username, password string, onRequest ...func()) *httptest.Server {
	t.Helper()
	authorized := func(w http.ResponseWriter, r *http.Request) bool {
		for _, fn := range onRequest {
			fn()
		}
		if username == "" && password == "" {
			return true
		}
		user, pass, ok := r.BasicAuth()
		if !ok || user != username || pass != password {
			w.WriteHeader(http.StatusUnauthorized)
			return false
		}
		return true
	}
	writeData := func(w http.ResponseWriter, data any) {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{"code": 0, "message": "ok", "data": data})
	}

	mux := http.NewServeMux()
	mux.HandleFunc("/api/v1/config", func(w http.ResponseWriter, r *http.Request) {
		if !authorized(w, r) {
			return
		}
		writeData(w, map[string]any{"version": "direct-test"})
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
	return httptest.NewServer(mux)
}

func TestClusterDirectMode(t *testing.T) {
	SetConfigFile(filepath.Join(t.TempDir(), "config.json"))
	defer SetConfigFile("")
	defer func() { managementAuthDisabled = false }()

	slaveServer := newDirectSlaveServer(t, "user", "pass")
	defer slaveServer.Close()

	const slaveID = "cdir"
	store := newClusterStore()
	require.NoError(t, store.SaveSlave(cluster.SlaveRecord{
		ID:   slaveID,
		Name: "Direct LAN",
		Mode: cluster.SlaveModeDirect,
		Direct: &cluster.DirectConfig{
			URL:      slaveServer.URL,
			Username: "user",
			Password: "pass",
		},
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

	remoteID := cluster.GlobalDeviceID(slaveID, "d-demo")
	waitForCondition(t, 5*time.Second, func() bool {
		master := getActiveClusterMaster()
		if master == nil {
			return false
		}
		for _, dev := range master.RemoteDevices("demo") {
			if dev.ID == remoteID {
				return true
			}
		}
		return false
	})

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
	assert.Equal(t, "Direct LAN", found.SlaveName)

	{
		req, err := http.NewRequest(
			http.MethodPost,
			server.URL+"/api/v1/devices/"+remoteID+"/shell",
			strings.NewReader(`{"command":"echo hi"}`),
		)
		require.NoError(t, err)
		req.Header.Set("Content-Type", "application/json")
		req.AddCookie(nicknameCookie("direct-test"))
		resp, err = http.DefaultClient.Do(req)
		require.NoError(t, err)
	}
	defer resp.Body.Close()
	var shell struct {
		Data struct {
			Output string `json:"output"`
		} `json:"data"`
	}
	require.NoError(t, json.NewDecoder(resp.Body).Decode(&shell))
	assert.Equal(t, "direct-shell-ok", shell.Data.Output)

	resp, err = http.Get(server.URL + "/api/v1/cluster/slaves")
	require.NoError(t, err)
	defer resp.Body.Close()
	var slaves struct {
		Data []cluster.SlaveView `json:"data"`
	}
	require.NoError(t, json.NewDecoder(resp.Body).Decode(&slaves))
	require.Len(t, slaves.Data, 1)
	assert.Equal(t, cluster.SlaveModeDirect, slaves.Data[0].Mode)
	assert.Equal(t, slaveServer.URL, slaves.Data[0].URL)
	assert.True(t, slaves.Data[0].Online)
}

func TestClusterDirectCreateAndEdit(t *testing.T) {
	SetConfigFile(filepath.Join(t.TempDir(), "config.json"))
	defer SetConfigFile("")
	defer func() { managementAuthDisabled = false }()

	slaveServer := newDirectSlaveServer(t, "user", "pass")
	defer slaveServer.Close()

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

	// A direct node must provide the slave's API token.
	missingToken := fmt.Sprintf(
		`{"name":"No Token","mode":"direct","direct":{"url":%q}}`,
		slaveServer.URL,
	)
	resp, err := http.Post(server.URL+"/api/v1/cluster/slaves", "application/json", strings.NewReader(missingToken))
	require.NoError(t, err)
	_ = resp.Body.Close()
	require.Equal(t, http.StatusBadRequest, resp.StatusCode)

	const slaveToken = "ua-direct-slave-token" // pragma: allowlist secret
	body := fmt.Sprintf(
		`{"name":"Created Direct","mode":"direct","direct":{"url":%q,"token":%q,"username":"user","password":"pass"}}`,
		slaveServer.URL,
		slaveToken,
	)
	resp, err = http.Post(server.URL+"/api/v1/cluster/slaves", "application/json", strings.NewReader(body))
	require.NoError(t, err)
	createBody := new(strings.Builder)
	_, _ = io.Copy(createBody, resp.Body)
	_ = resp.Body.Close()
	require.Equal(t, http.StatusOK, resp.StatusCode, createBody.String())
	assert.NotContains(t, createBody.String(), slaveToken, "the plaintext token must not be returned")
	var created struct {
		Data struct {
			Slave cluster.SlaveView `json:"slave"`
			Token string            `json:"token"`
		} `json:"data"`
	}
	require.NoError(t, json.Unmarshal([]byte(createBody.String()), &created))
	assert.Equal(t, cluster.SlaveModeDirect, created.Data.Slave.Mode)
	assert.Equal(t, slaveServer.URL, created.Data.Slave.URL)
	assert.True(t, created.Data.Slave.HasToken)
	assert.Empty(t, created.Data.Token)

	// An explicit empty token is rejected, while omitting it keeps the stored
	// one so the edit form can leave the field blank.
	emptyToken := fmt.Sprintf(`{"direct":{"url":%q,"token":""}}`, slaveServer.URL)
	req, err := http.NewRequest(
		http.MethodPatch,
		server.URL+"/api/v1/cluster/slaves/"+created.Data.Slave.ID,
		strings.NewReader(emptyToken),
	)
	require.NoError(t, err)
	req.Header.Set("Content-Type", "application/json")
	resp, err = http.DefaultClient.Do(req)
	require.NoError(t, err)
	_ = resp.Body.Close()
	assert.Equal(t, http.StatusBadRequest, resp.StatusCode)

	patch := fmt.Sprintf(`{"direct":{"url":%q,"username":"user","password":""}}`, slaveServer.URL)
	req, err = http.NewRequest(
		http.MethodPatch,
		server.URL+"/api/v1/cluster/slaves/"+created.Data.Slave.ID,
		strings.NewReader(patch),
	)
	require.NoError(t, err)
	req.Header.Set("Content-Type", "application/json")
	resp, err = http.DefaultClient.Do(req)
	require.NoError(t, err)
	defer resp.Body.Close()
	require.Equal(t, http.StatusOK, resp.StatusCode)
	var updated struct {
		Data cluster.SlaveView `json:"data"`
	}
	require.NoError(t, json.NewDecoder(resp.Body).Decode(&updated))
	assert.Equal(t, slaveServer.URL, updated.Data.URL)
	assert.Equal(t, "user", updated.Data.Username)
	assert.True(t, updated.Data.HasToken)

	resp, err = http.Post(
		server.URL+"/api/v1/cluster/slaves/"+created.Data.Slave.ID+"/rotate-token",
		"application/json",
		nil,
	)
	require.NoError(t, err)
	defer resp.Body.Close()
	assert.Equal(t, http.StatusBadRequest, resp.StatusCode)
}

func TestClusterDirectModeAuthFailure(t *testing.T) {
	SetConfigFile(filepath.Join(t.TempDir(), "config.json"))
	defer SetConfigFile("")
	defer func() { managementAuthDisabled = false }()

	var requests atomic.Int32
	slaveServer := newDirectSlaveServer(t, "user", "pass", func() { requests.Add(1) })
	defer slaveServer.Close()

	const slaveID = "cfail"
	store := newClusterStore()
	require.NoError(t, store.SaveSlave(cluster.SlaveRecord{
		ID:   slaveID,
		Name: "Wrong Creds",
		Mode: cluster.SlaveModeDirect,
		Direct: &cluster.DirectConfig{
			URL:      slaveServer.URL,
			Username: "user",
			Password: "wrong",
		},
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

	waitForCondition(t, 5*time.Second, func() bool { return requests.Load() > 0 })

	waitForCondition(t, 5*time.Second, func() bool {
		resp, err := http.Get(server.URL + "/api/v1/cluster/slaves")
		if err != nil {
			return false
		}
		defer resp.Body.Close()
		var slaves struct {
			Data []cluster.SlaveView `json:"data"`
		}
		if err := json.NewDecoder(resp.Body).Decode(&slaves); err != nil {
			return false
		}
		return len(slaves.Data) == 1 && !slaves.Data[0].Online
	})
}

func TestClusterDirectModeWithoutAuth(t *testing.T) {
	SetConfigFile(filepath.Join(t.TempDir(), "config.json"))
	defer SetConfigFile("")
	defer func() { managementAuthDisabled = false }()

	slaveServer := newDirectSlaveServer(t, "", "")
	defer slaveServer.Close()

	const slaveID = "cnoauth"
	store := newClusterStore()
	require.NoError(t, store.SaveSlave(cluster.SlaveRecord{
		ID:   slaveID,
		Name: "Direct No Auth",
		Mode: cluster.SlaveModeDirect,
		Direct: &cluster.DirectConfig{
			URL: slaveServer.URL,
		},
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

	remoteID := cluster.GlobalDeviceID(slaveID, "d-demo")
	waitForCondition(t, 5*time.Second, func() bool {
		master := getActiveClusterMaster()
		if master == nil {
			return false
		}
		for _, dev := range master.RemoteDevices("demo") {
			if dev.ID == remoteID {
				return true
			}
		}
		return false
	})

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
	assert.True(t, found.SlaveOnline)
}

// TestClusterDirectInternalRequestsCarryPresenceMode exercises the master's own
// device calls (/connect and its DELETE release) against a direct slave. They
// must authenticate with the API token and carry the control mode header, or a
// presence-enabled slave would reject them with 423/403.
func TestClusterDirectInternalRequestsCarryPresenceMode(t *testing.T) {
	SetConfigFile(filepath.Join(t.TempDir(), "config.json"))
	defer SetConfigFile("")
	defer func() { managementAuthDisabled = false }()

	const (
		slaveID = "cdirectmode"
		token   = "ua-direct-presence-token" // pragma: allowlist secret
	)
	seen := make(chan string, 8)
	slaveServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer "+token {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		write := func(data any) {
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(map[string]any{"code": 0, "message": "ok", "data": data})
		}
		switch r.URL.Path {
		case "/api/v1/cluster/info":
			write(map[string]any{"node_id": "node-direct-slave", "version": "1.0.0"})
		case "/api/v1/config":
			write(map[string]any{"version": "1.0.0"})
		case "/api/v1/devices":
			if r.URL.Query().Get("platform") == "demo" {
				write([]map[string]any{{
					"platform": "demo",
					"id":       "d-demo",
					"props":    map[string]any{"serial": "demo", "model": "Direct Demo"},
				}})
				return
			}
			write([]any{})
		case "/api/v1/devices/d-demo/connect":
			seen <- r.Method + " " + r.Header.Get(cluster.PresenceModeHeader)
			if r.Method == http.MethodDelete {
				write(nil)
				return
			}
			write(map[string]any{"type": "tcp", "transport": "adb", "endpoint": "127.0.0.1:5555"})
		default:
			write(map[string]any{})
		}
	}))
	defer slaveServer.Close()

	store := newClusterStore()
	require.NoError(t, store.SaveSlave(cluster.SlaveRecord{
		ID:        slaveID,
		Name:      "Direct Mode",
		Mode:      cluster.SlaveModeDirect,
		Direct:    &cluster.DirectConfig{URL: slaveServer.URL, Token: token},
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

	globalID := cluster.GlobalDeviceID(slaveID, "d-demo")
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

	do := func(method string) *http.Response {
		req, err := http.NewRequest(method, server.URL+"/api/v1/devices/"+globalID+"/connect", nil)
		require.NoError(t, err)
		req.AddCookie(nicknameCookie("direct-mode-test"))
		resp, err := http.DefaultClient.Do(req)
		require.NoError(t, err)
		return resp
	}
	resp := do(http.MethodGet)
	require.Equal(t, http.StatusOK, resp.StatusCode)
	_ = resp.Body.Close()
	resp = do(http.MethodDelete)
	require.Equal(t, http.StatusOK, resp.StatusCode)
	_ = resp.Body.Close()

	for _, want := range []string{"GET " + cluster.PresenceModeControl, "DELETE " + cluster.PresenceModeControl} {
		select {
		case got := <-seen:
			assert.Equal(t, want, got)
		case <-time.After(time.Second):
			t.Fatalf("slave did not receive %q", want)
		}
	}
}
