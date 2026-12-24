package cluster

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	"github.com/labstack/echo/v4"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestMasterUpgradeSlaveForwardsToSlave(t *testing.T) {
	const (
		slaveID = "upgslave"
		secret  = "upgrade-secret" // pragma: allowlist secret
	)
	store := newMemoryStore()
	require.NoError(t, store.SaveSlave(SlaveRecord{
		ID:        slaveID,
		Name:      "upgrade-node",
		TokenHash: HashSecret(secret),
		CreatedAt: time.Now(),
	}))
	master := NewMaster(store, MasterConfig{Version: "test", Relay: ADBRelayConfig{Bind: "127.0.0.1"}})
	defer master.Close()

	e := echo.New()
	master.RegisterRoutes(e, nil)
	server := httptest.NewServer(e)
	defer server.Close()

	var upgradeCalls atomic.Int32
	handler := http.NewServeMux()
	handler.HandleFunc("/api/v1/cluster/devices", func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{"code": 0, "data": Snapshot{}})
	})
	handler.HandleFunc("/api/v1/cluster/upgrade", func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
			return
		}
		upgradeCalls.Add(1)
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusAccepted)
		_ = json.NewEncoder(w).Encode(map[string]any{
			"code":    0,
			"message": "upgrade requested",
			"data":    map[string]any{"status": "upgrading"},
		})
	})
	agent, err := NewAgent(AgentConfig{
		MasterURL: server.URL,
		Token:     NewToken(slaveID, secret),
		Name:      "upgrade-node",
		Version:   "1.0.0",
	}, handler)
	require.NoError(t, err)
	agent.Start(context.Background())
	defer agent.Stop()
	waitFor(t, 5*time.Second, func() bool { return master.currentSession(slaveID, SessionControl) != nil })

	resp, err := http.Post(server.URL+"/api/v1/cluster/slaves/"+slaveID+"/upgrade", "application/json", nil)
	require.NoError(t, err)
	defer resp.Body.Close()
	require.Equal(t, http.StatusAccepted, resp.StatusCode)
	assert.Equal(t, int32(1), upgradeCalls.Load())

	assert.Equal(t, "127.0.0.1", master.view(SlaveRecord{ID: slaveID}).IP)
}

func TestSlaveViewReportsNodeIP(t *testing.T) {
	store := newMemoryStore()
	direct := SlaveRecord{
		ID:        "direct-node",
		Name:      "Direct",
		Mode:      SlaveModeDirect,
		Direct:    &DirectConfig{URL: "https://190.92.254.177:33299", Token: "token"},
		CreatedAt: time.Now(),
	}
	push := SlaveRecord{
		ID:        "push-node",
		Name:      "Push",
		TokenHash: HashSecret("push-secret"), // pragma: allowlist secret
		CreatedAt: time.Now(),
	}
	require.NoError(t, store.SaveSlave(direct))
	require.NoError(t, store.SaveSlave(push))

	master := NewMaster(store, MasterConfig{Version: "test", Relay: ADBRelayConfig{Bind: "127.0.0.1"}})
	defer master.Close()

	assert.Equal(t, "190.92.254.177", master.view(direct).IP)

	master.mu.Lock()
	master.slaves[push.ID].remoteIP = "172.23.172.62"
	master.mu.Unlock()
	assert.Equal(t, "172.23.172.62", master.view(push).IP)

	assert.Equal(t, "", directHostIP("https://slave.example.com:33299"))
}

func TestMasterUpgradeSlaveRejectsOfflineAndDisabled(t *testing.T) {
	const (
		slaveID = "offlineslave"
		secret  = "offline-secret" // pragma: allowlist secret
	)
	store := newMemoryStore()
	require.NoError(t, store.SaveSlave(SlaveRecord{
		ID:        slaveID,
		Name:      "offline",
		TokenHash: HashSecret(secret),
		CreatedAt: time.Now(),
	}))
	master := NewMaster(store, MasterConfig{Version: "test", Relay: ADBRelayConfig{Bind: "127.0.0.1"}})
	defer master.Close()
	e := echo.New()
	master.RegisterRoutes(e, nil)
	server := httptest.NewServer(e)
	defer server.Close()

	resp, err := http.Post(server.URL+"/api/v1/cluster/slaves/"+slaveID+"/upgrade", "application/json", nil)
	require.NoError(t, err)
	defer resp.Body.Close()
	assert.Equal(t, http.StatusConflict, resp.StatusCode)

	require.NoError(t, store.SaveSlave(SlaveRecord{
		ID:        slaveID,
		Name:      "offline",
		TokenHash: HashSecret(secret),
		Disabled:  true,
		CreatedAt: time.Now(),
	}))
	master.ensureState(SlaveRecord{ID: slaveID, Disabled: true})
	resp2, err := http.Post(server.URL+"/api/v1/cluster/slaves/"+slaveID+"/upgrade", "application/json", nil)
	require.NoError(t, err)
	defer resp2.Body.Close()
	assert.Equal(t, http.StatusConflict, resp2.StatusCode)
}

func TestMasterUpgradeSlaveMapsUnsupportedSlaveStatus(t *testing.T) {
	for _, slaveStatus := range []int{http.StatusNotFound, http.StatusMethodNotAllowed, http.StatusNotImplemented} {
		t.Run(http.StatusText(slaveStatus), func(t *testing.T) {
			const (
				slaveID = "oldslave"
				secret  = "old-secret" // pragma: allowlist secret
			)
			store := newMemoryStore()
			require.NoError(t, store.SaveSlave(SlaveRecord{
				ID:        slaveID,
				Name:      "old-node",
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
			handler.HandleFunc("/api/v1/cluster/upgrade", func(w http.ResponseWriter, r *http.Request) {
				w.WriteHeader(slaveStatus)
			})
			agent, err := NewAgent(AgentConfig{
				MasterURL: server.URL,
				Token:     NewToken(slaveID, secret),
				Name:      "old-node",
				Version:   "0.9.0",
			}, handler)
			require.NoError(t, err)
			agent.Start(context.Background())
			defer agent.Stop()
			waitFor(t, 5*time.Second, func() bool { return master.currentSession(slaveID, SessionControl) != nil })

			resp, err := http.Post(server.URL+"/api/v1/cluster/slaves/"+slaveID+"/upgrade", "application/json", nil)
			require.NoError(t, err)
			defer resp.Body.Close()
			require.Equal(t, http.StatusConflict, resp.StatusCode)
			var body struct {
				Code    int    `json:"code"`
				Message string `json:"message"`
			}
			require.NoError(t, json.NewDecoder(resp.Body).Decode(&body))
			assert.Equal(t, "slave does not support upgrade; upgrade it manually first", body.Message)
		})
	}
}
