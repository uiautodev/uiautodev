package ios

import (
	"context"
	"encoding/json"
	"net"
	"net/http"
	"net/http/httptest"
	"strconv"
	"testing"
	"time"

	"github.com/danielpaulus/go-ios/ios/tunnel"
)

func newTestTunnelManager(t *testing.T) *tunnel.TunnelManager {
	t.Helper()
	pm, err := tunnel.NewPairRecordManager(t.TempDir())
	if err != nil {
		t.Fatalf("NewPairRecordManager: %v", err)
	}
	return tunnel.NewTunnelManagerForDevice(pm, true, "", 0)
}

func TestIOSTunnelInfoMux(t *testing.T) {
	manager := newTestTunnelManager(t)
	shutdownCalled := make(chan struct{}, 1)
	handler := iosTunnelInfoMux(manager, func() { shutdownCalled <- struct{}{} })

	tests := []struct {
		name   string
		method string
		path   string
		want   int
	}{
		{"health", http.MethodGet, "/health", http.StatusOK},
		{"health method", http.MethodPost, "/health", http.StatusMethodNotAllowed},
		{"ready before first update", http.MethodGet, "/ready", http.StatusServiceUnavailable},
		{"ready method", http.MethodPost, "/ready", http.StatusMethodNotAllowed},
		{"missing udid", http.MethodGet, "/tunnel/", http.StatusBadRequest},
		{"unknown tunnel", http.MethodGet, "/tunnel/unknown", http.StatusNotFound},
		{"tunnel method", http.MethodPost, "/tunnel/unknown", http.StatusMethodNotAllowed},
		{"delete unknown tunnel", http.MethodDelete, "/tunnel/unknown", http.StatusNotFound},
		{"tunnels", http.MethodGet, "/tunnels", http.StatusOK},
		{"tunnels method", http.MethodPost, "/tunnels", http.StatusMethodNotAllowed},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			rec := httptest.NewRecorder()
			handler.ServeHTTP(rec, httptest.NewRequest(tc.method, tc.path, nil))
			if rec.Code != tc.want {
				t.Fatalf("%s %s status = %d, want %d", tc.method, tc.path, rec.Code, tc.want)
			}
			if tc.path == "/tunnels" && rec.Code == http.StatusOK {
				var tunnels []tunnel.Tunnel
				if err := json.Unmarshal(rec.Body.Bytes(), &tunnels); err != nil {
					t.Fatalf("decode /tunnels: %v", err)
				}
				if len(tunnels) != 0 {
					t.Fatalf("/tunnels = %+v, want empty", tunnels)
				}
			}
		})
	}

	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/shutdown", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /shutdown status = %d, want 200", rec.Code)
	}
	select {
	case <-shutdownCalled:
	case <-time.After(time.Second):
		t.Fatal("shutdown callback was not invoked")
	}
}

func TestCloseLegacyIOSAgent(t *testing.T) {
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	port := listener.Addr().(*net.TCPAddr).Port
	var server *http.Server
	server = &http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/shutdown" {
			t.Errorf("legacy agent received %s %s", r.Method, r.URL.Path)
		}
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte("shutting down"))
		go func() {
			time.Sleep(20 * time.Millisecond)
			_ = server.Close()
		}()
	})}
	go func() { _ = server.Serve(listener) }()
	t.Cleanup(func() { _ = server.Close() })

	t.Setenv("GO_IOS_AGENT_HOST", "127.0.0.1")
	t.Setenv("GO_IOS_AGENT_PORT", strconv.Itoa(port))
	if !CheckIOSUserspaceTunnel() {
		t.Fatal("fake legacy agent should be listening")
	}
	if err := closeLegacyIOSAgent(); err != nil {
		t.Fatalf("closeLegacyIOSAgent: %v", err)
	}
	if CheckIOSUserspaceTunnel() {
		t.Fatal("legacy agent port should be released")
	}
}

func TestStopIOSTunnelReleasesPort(t *testing.T) {
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	port := listener.Addr().(*net.TCPAddr).Port
	t.Setenv("GO_IOS_AGENT_HOST", "127.0.0.1")
	t.Setenv("GO_IOS_AGENT_PORT", strconv.Itoa(port))

	_, cancel := context.WithCancel(context.Background())
	server := &http.Server{Handler: http.NewServeMux()}
	state := &iosTunnelState{
		manager:  &tunnel.TunnelManager{},
		server:   server,
		listener: listener,
		cancel:   cancel,
		done:     make(chan struct{}),
	}
	go func() {
		defer close(state.done)
		_ = server.Serve(listener)
	}()

	original := activeIOSTunnel
	activeIOSTunnel = state
	t.Cleanup(func() {
		activeIOSTunnel = original
		if activeIOSTunnel != nil {
			stopIOSUserspaceTunnelLocked()
		}
	})

	if !CheckIOSUserspaceTunnel() {
		t.Fatal("tunnel API should be listening before stop")
	}
	stopIOSUserspaceTunnelLocked()
	if activeIOSTunnel != nil {
		t.Fatal("activeIOSTunnel should be cleared after stop")
	}
	if CheckIOSUserspaceTunnel() {
		t.Fatal("tunnel API port should be released after stop")
	}
}
