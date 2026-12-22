package ios

import (
	"context"
	"encoding/json"
	"net"
	"net/http"
	"net/http/httptest"
	"strconv"
	"sync"
	"testing"
	"time"

	"github.com/danielpaulus/go-ios/ios/tunnel"
)

type fakeIOSTunnelManager struct {
	mu            sync.Mutex
	tunnels       map[string]tunnel.Tunnel
	updateStarted chan struct{}
	updateGate    <-chan struct{}
	closeOnce     sync.Once
	closed        chan struct{}
}

func newFakeIOSTunnelManager(tunnels ...tunnel.Tunnel) *fakeIOSTunnelManager {
	m := &fakeIOSTunnelManager{
		tunnels: make(map[string]tunnel.Tunnel),
		closed:  make(chan struct{}),
	}
	for _, t := range tunnels {
		m.tunnels[t.Udid] = t
	}
	return m
}

func (f *fakeIOSTunnelManager) UpdateTunnels(context.Context) error {
	if f.updateStarted != nil {
		select {
		case f.updateStarted <- struct{}{}:
		default:
		}
	}
	if f.updateGate != nil {
		<-f.updateGate
	}
	return nil
}

func (f *fakeIOSTunnelManager) Close() error {
	f.closeOnce.Do(func() { close(f.closed) })
	return nil
}

func (f *fakeIOSTunnelManager) FirstUpdateCompleted() bool { return true }

func (f *fakeIOSTunnelManager) FindTunnel(udid string) (tunnel.Tunnel, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.tunnels[udid], nil
}

func (f *fakeIOSTunnelManager) ListTunnels() ([]tunnel.Tunnel, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	list := make([]tunnel.Tunnel, 0, len(f.tunnels))
	for _, info := range f.tunnels {
		list = append(list, info)
	}
	return list, nil
}

func (f *fakeIOSTunnelManager) RemoveTunnel(_ context.Context, udid string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if _, ok := f.tunnels[udid]; !ok {
		return tunnel.ErrTunnelNotFound
	}
	delete(f.tunnels, udid)
	return nil
}

func (f *fakeIOSTunnelManager) removeTunnel(udid string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	delete(f.tunnels, udid)
}

func (f *fakeIOSTunnelManager) isClosed() bool {
	select {
	case <-f.closed:
		return true
	default:
		return false
	}
}

func freeTestPort(t *testing.T) int {
	t.Helper()
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	port := listener.Addr().(*net.TCPAddr).Port
	_ = listener.Close()
	return port
}

func installTestIOSTunnelHooks(t *testing.T, port int, factory func() iosTunnelController) {
	t.Helper()
	t.Setenv("GO_IOS_AGENT_HOST", "127.0.0.1")
	t.Setenv("GO_IOS_AGENT_PORT", strconv.Itoa(port))
	dir := t.TempDir()
	originalDir := iosTunnelPairRecordDir
	originalFactory := newIOSTunnelManager
	iosTunnelPairRecordDir = func() string { return dir }
	newIOSTunnelManager = func(tunnel.PairRecordManager, bool, string, int) iosTunnelController {
		return factory()
	}
	t.Cleanup(func() {
		stopIOSUserspaceTunnel()
		iosTunnelPairRecordDir = originalDir
		newIOSTunnelManager = originalFactory
	})
}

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

func TestStopIOSTunnelWaitsForUpdateLoop(t *testing.T) {
	port := freeTestPort(t)
	gate := make(chan struct{})
	started := make(chan struct{}, 1)
	manager := newFakeIOSTunnelManager()
	manager.updateGate = gate
	manager.updateStarted = started
	installTestIOSTunnelHooks(t, port, func() iosTunnelController { return manager })

	if err := EnsureIOSUserspaceTunnel(); err != nil {
		t.Fatalf("EnsureIOSUserspaceTunnel: %v", err)
	}
	select {
	case <-started:
	case <-time.After(time.Second):
		t.Fatal("update loop did not start")
	}

	stopped := make(chan struct{})
	go func() {
		defer close(stopped)
		stopIOSUserspaceTunnel()
	}()
	select {
	case <-stopped:
		t.Fatal("stop returned before in-flight UpdateTunnels finished")
	case <-time.After(150 * time.Millisecond):
	}
	if manager.isClosed() {
		t.Fatal("manager was closed while UpdateTunnels could still publish a tunnel")
	}

	close(gate)
	select {
	case <-stopped:
	case <-time.After(2 * time.Second):
		t.Fatal("stop did not finish after the update loop exited")
	}
	if !manager.isClosed() {
		t.Fatal("manager was not closed after the update loop exited")
	}
}

func TestEnsureIOSTunnelForDeviceReusesAndRestarts(t *testing.T) {
	port := freeTestPort(t)
	udid := "0000FE01-0000000000000001"
	first := newFakeIOSTunnelManager(tunnel.Tunnel{Udid: udid, Address: "fd00::1", RsdPort: 1234})
	second := newFakeIOSTunnelManager(tunnel.Tunnel{Udid: udid, Address: "fd00::2", RsdPort: 1234})
	managers := []*fakeIOSTunnelManager{first, second}
	created := 0
	installTestIOSTunnelHooks(t, port, func() iosTunnelController {
		manager := managers[created]
		created++
		return manager
	})

	if err := EnsureIOSUserspaceTunnelForDevice(udid); err != nil {
		t.Fatalf("first EnsureIOSUserspaceTunnelForDevice: %v", err)
	}
	if created != 1 {
		t.Fatalf("created %d managers, want 1", created)
	}
	if err := EnsureIOSUserspaceTunnelForDevice(udid); err != nil {
		t.Fatalf("second EnsureIOSUserspaceTunnelForDevice: %v", err)
	}
	if created != 1 {
		t.Fatalf("healthy tunnel restarted: created %d managers", created)
	}
	if first.isClosed() {
		t.Fatal("healthy manager was closed")
	}

	first.removeTunnel(udid)
	if CheckIOSUserspaceTunnelForDevice(udid) {
		t.Fatal("stale tunnel should no longer be exposed")
	}
	if err := EnsureIOSUserspaceTunnelForDevice(udid); err != nil {
		t.Fatalf("restart EnsureIOSUserspaceTunnelForDevice: %v", err)
	}
	if created != 2 {
		t.Fatalf("stale restart created %d managers, want 2", created)
	}
	if !first.isClosed() {
		t.Fatal("stale manager was not closed")
	}
	if second.isClosed() {
		t.Fatal("new manager should stay active")
	}
	if !CheckIOSUserspaceTunnelForDevice(udid) {
		t.Fatal("restarted tunnel is not exposed on the API")
	}
}

func TestEnsureIOSTunnelReplacesLegacyAgent(t *testing.T) {
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	port := listener.Addr().(*net.TCPAddr).Port
	legacyStopped := make(chan struct{})
	var server *http.Server
	server = &http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/shutdown" {
			http.NotFound(w, r)
			return
		}
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte("shutting down"))
		go func() {
			time.Sleep(20 * time.Millisecond)
			_ = server.Close()
			close(legacyStopped)
		}()
	})}
	go func() { _ = server.Serve(listener) }()
	t.Cleanup(func() { _ = server.Close() })

	manager := newFakeIOSTunnelManager()
	created := 0
	installTestIOSTunnelHooks(t, port, func() iosTunnelController {
		created++
		return manager
	})
	if !CheckIOSUserspaceTunnel() {
		t.Fatal("fake legacy agent should be listening")
	}
	if err := EnsureIOSUserspaceTunnel(); err != nil {
		t.Fatalf("EnsureIOSUserspaceTunnel: %v", err)
	}
	select {
	case <-legacyStopped:
	case <-time.After(time.Second):
		t.Fatal("legacy agent was not shut down")
	}
	if created != 1 {
		t.Fatalf("created %d managers, want 1", created)
	}
	if !CheckIOSUserspaceTunnel() {
		t.Fatal("in-process tunnel API should be listening after takeover")
	}
	if err := EnsureIOSUserspaceTunnel(); err != nil {
		t.Fatalf("second EnsureIOSUserspaceTunnel: %v", err)
	}
	if created != 1 {
		t.Fatalf("healthy in-process tunnel was restarted: created %d managers", created)
	}
}

func TestStopIOSTunnelRecoversWhenUpdateHangs(t *testing.T) {
	port := freeTestPort(t)
	gate := make(chan struct{})
	started := make(chan struct{}, 1)
	manager := newFakeIOSTunnelManager()
	manager.updateGate = gate
	manager.updateStarted = started
	installTestIOSTunnelHooks(t, port, func() iosTunnelController { return manager })

	originalTimeout := iosTunnelUpdateShutdownTimeout
	iosTunnelUpdateShutdownTimeout = 50 * time.Millisecond
	var gateOnce sync.Once
	release := func() { gateOnce.Do(func() { close(gate) }) }
	t.Cleanup(func() {
		iosTunnelUpdateShutdownTimeout = originalTimeout
		release()
	})

	if err := EnsureIOSUserspaceTunnel(); err != nil {
		t.Fatalf("EnsureIOSUserspaceTunnel: %v", err)
	}
	select {
	case <-started:
	case <-time.After(time.Second):
		t.Fatal("update loop did not start")
	}

	start := time.Now()
	stopIOSUserspaceTunnel()
	if elapsed := time.Since(start); elapsed > time.Second {
		t.Fatalf("stop blocked for %v despite update timeout", elapsed)
	}
	if !manager.isClosed() {
		t.Fatal("manager should be closed after the update wait times out")
	}
	release()
}

func TestIOSSupportsUserspaceTunnel(t *testing.T) {
	cases := map[string]bool{
		"":       false,
		"16.7.8": false,
		"17.0":   false,
		"17.4":   false,
		"17.4.0": false,
		"17.4.1": true,
		"17.5":   true,
		"18.0":   true,
		"27.2":   true,
	}
	for version, want := range cases {
		if got := iosSupportsUserspaceTunnel(version); got != want {
			t.Errorf("iosSupportsUserspaceTunnel(%q) = %v, want %v", version, got, want)
		}
	}
}
