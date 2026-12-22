package ios

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/adrg/xdg"
	"github.com/danielpaulus/go-ios/ios"
	"github.com/danielpaulus/go-ios/ios/tunnel"
)

// iosTunnelMu serializes starting and stopping the in-process userspace
// tunnel. The tunnel agent is process-wide (one HTTP API port and one pair
// record directory shared by every device), so concurrent EnsureWDA calls for
// different devices must not start it more than once.
var iosTunnelMu sync.Mutex

// iosTunnelController is the subset of tunnel.TunnelManager this package uses.
// Keeping it as an interface lets tests inject a fake manager without touching
// real devices.
type iosTunnelController interface {
	UpdateTunnels(ctx context.Context) error
	Close() error
	FirstUpdateCompleted() bool
	FindTunnel(udid string) (tunnel.Tunnel, error)
	ListTunnels() ([]tunnel.Tunnel, error)
	RemoveTunnel(ctx context.Context, serialNumber string) error
}

var (
	iosTunnelPairRecordDir = func() string {
		return filepath.Join(xdg.DataHome, "uiautodev", "ios-pair-records")
	}
	newIOSTunnelManager = func(pairRecords tunnel.PairRecordManager, userspace bool, udid string, basePort int) iosTunnelController {
		return tunnel.NewTunnelManagerForDevice(pairRecords, userspace, udid, basePort)
	}
)

// iosTunnelState is the process-wide tunnel agent singleton. A nil state means
// this process has not started its own tunnel; an external legacy agent may
// still be holding the HTTP API port in that case.
type iosTunnelState struct {
	manager    iosTunnelController
	server     *http.Server
	listener   net.Listener
	cancel     context.CancelFunc
	updateDone chan struct{}
	done       chan struct{}
}

var activeIOSTunnel *iosTunnelState

// iosTunnelUpdateShutdownTimeout bounds how long stopping the tunnel waits for
// an in-flight UpdateTunnels call. Parts of go-ios's tunnel handshake do not
// honor context cancellation, so waiting forever would hold iosTunnelMu and
// block every later iOS request.
var iosTunnelUpdateShutdownTimeout = 15 * time.Second

// EnsureIOSUserspaceTunnelForDevice ensures the userspace tunnel is running and
// exposes an RSD entry for the given device. A listening HTTP API is not enough:
// a stale tunnel agent can keep the port open while no tunnel exists.
func EnsureIOSUserspaceTunnelForDevice(udid string) error {
	if hasInProcessIOSTunnel() && CheckIOSUserspaceTunnelForDevice(udid) {
		return nil
	}

	iosTunnelMu.Lock()
	defer iosTunnelMu.Unlock()

	if activeIOSTunnel != nil && CheckIOSUserspaceTunnelForDevice(udid) {
		return nil
	}

	// A tunnel API that is up but does not know this device is stale; restart
	// it before starting a fresh tunnel. Legacy external agents must also be
	// shut down so their port is released for the in-process tunnel server.
	if activeIOSTunnel == nil && CheckIOSUserspaceTunnel() {
		slog.Info("closing legacy iOS userspace tunnel agent", "device", udid)
		if err := closeLegacyIOSAgent(); err != nil {
			return fmt.Errorf("failed to close legacy iOS tunnel agent: %w", err)
		}
	} else if activeIOSTunnel != nil {
		slog.Info("iOS userspace tunnel is stale, restarting...", "device", udid)
		stopIOSUserspaceTunnelLocked()
	}

	if err := startIOSUserspaceTunnelLocked(); err != nil {
		return err
	}
	deadline := time.Now().Add(15 * time.Second)
	for time.Now().Before(deadline) {
		if CheckIOSUserspaceTunnelForDevice(udid) {
			return nil
		}
		time.Sleep(500 * time.Millisecond)
	}
	return fmt.Errorf("iOS userspace tunnel did not expose device %s within timeout", udid)
}

// EnsureIOSUserspaceTunnel ensures the in-process userspace tunnel agent is
// running. A legacy external agent holding the API port is shut down first so
// the port is released for the in-process server.
func EnsureIOSUserspaceTunnel() error {
	if hasInProcessIOSTunnel() && CheckIOSUserspaceTunnel() {
		return nil
	}

	iosTunnelMu.Lock()
	defer iosTunnelMu.Unlock()

	if activeIOSTunnel != nil && CheckIOSUserspaceTunnel() {
		return nil
	}
	if activeIOSTunnel == nil && CheckIOSUserspaceTunnel() {
		slog.Info("closing legacy iOS userspace tunnel agent")
		if err := closeLegacyIOSAgent(); err != nil {
			return fmt.Errorf("failed to close legacy iOS tunnel agent: %w", err)
		}
	}
	return startIOSUserspaceTunnelLocked()
}

// hasInProcessIOSTunnel reports whether this process owns the tunnel server.
func hasInProcessIOSTunnel() bool {
	iosTunnelMu.Lock()
	defer iosTunnelMu.Unlock()
	return activeIOSTunnel != nil
}

// closeLegacyIOSAgent asks a tunnel agent started by an older build to shut
// down and waits until its HTTP API port is free. The go-ios /shutdown handler
// exits its own process after one second, so poll until the port closes.
func closeLegacyIOSAgent() error {
	// CloseAgent has a very short HTTP timeout and the legacy agent stops after
	// replying, so a timeout does not mean the request was not handled; always
	// wait for the port to actually close.
	closeErr := tunnel.CloseAgent()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		if !CheckIOSUserspaceTunnel() {
			return nil
		}
		time.Sleep(100 * time.Millisecond)
	}
	if closeErr != nil {
		return closeErr
	}
	return fmt.Errorf("legacy iOS tunnel agent did not release port %d", ios.HttpApiPort())
}

func startIOSUserspaceTunnelLocked() error {
	if activeIOSTunnel != nil {
		stopIOSUserspaceTunnelLocked()
	}
	if CheckIOSUserspaceTunnel() {
		if err := closeLegacyIOSAgent(); err != nil {
			return fmt.Errorf("failed to release iOS tunnel API port: %w", err)
		}
	}

	slog.Info("iOS userspace tunnel not running, starting in-process...")
	pairRecordPath := iosTunnelPairRecordDir()
	if err := os.MkdirAll(pairRecordPath, 0700); err != nil {
		return fmt.Errorf("failed to create pair-record directory: %w", err)
	}
	if err := os.Chmod(pairRecordPath, 0700); err != nil {
		return fmt.Errorf("failed to chmod pair-record directory: %w", err)
	}
	pairRecords, err := tunnel.NewPairRecordManager(pairRecordPath)
	if err != nil {
		return fmt.Errorf("failed to create iOS pair record manager: %w", err)
	}

	manager := newIOSTunnelManager(pairRecords, true, "", ios.HttpApiPort())
	host := ios.HttpApiHost()
	port := ios.HttpApiPort()
	listener, err := net.Listen("tcp", net.JoinHostPort(host, strconv.Itoa(port)))
	if err != nil {
		_ = manager.Close()
		return fmt.Errorf("failed to listen for iOS tunnel API on %s:%d: %w", host, port, err)
	}

	ctx, cancel := context.WithCancel(context.Background())
	server := &http.Server{
		Handler:           iosTunnelInfoMux(manager, stopIOSUserspaceTunnel),
		ReadHeaderTimeout: 5 * time.Second,
	}
	state := &iosTunnelState{
		manager:    manager,
		server:     server,
		listener:   listener,
		cancel:     cancel,
		updateDone: make(chan struct{}),
		done:       make(chan struct{}),
	}
	activeIOSTunnel = state

	go func() {
		defer close(state.done)
		go func() {
			defer close(state.updateDone)
			updateIOSTunnelsLoop(ctx, manager)
		}()
		if err := server.Serve(listener); err != nil && !errors.Is(err, http.ErrServerClosed) {
			slog.Error("iOS tunnel API server stopped", "error", err)
		}
	}()

	if err := waitForIOSTunnelAPI(host, port, 15*time.Second); err != nil {
		stopIOSUserspaceTunnelLocked()
		return fmt.Errorf("iOS userspace tunnel did not start within timeout: %w", err)
	}
	slog.Info("iOS userspace tunnel started successfully")
	return nil
}

func updateIOSTunnelsLoop(ctx context.Context, manager iosTunnelController) {
	ticker := time.NewTicker(time.Second)
	defer ticker.Stop()
	for {
		if ctx.Err() != nil {
			return
		}
		if err := manager.UpdateTunnels(ctx); err != nil && ctx.Err() == nil {
			slog.Warn("failed to update iOS tunnels", "error", err)
		}
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}

func waitForIOSTunnelAPI(host string, port int, timeout time.Duration) error {
	deadline := time.Now().Add(timeout)
	for {
		conn, err := net.DialTimeout("tcp", net.JoinHostPort(host, strconv.Itoa(port)), time.Second)
		if err == nil {
			conn.Close()
			return nil
		}
		if time.Now().After(deadline) {
			return err
		}
		time.Sleep(100 * time.Millisecond)
	}
}

func stopIOSUserspaceTunnel() {
	iosTunnelMu.Lock()
	defer iosTunnelMu.Unlock()
	stopIOSUserspaceTunnelLocked()
}

// stopIOSUserspaceTunnelLocked stops the in-process tunnel agent and releases
// its HTTP API port. Caller holds iosTunnelMu.
func stopIOSUserspaceTunnelLocked() {
	state := activeIOSTunnel
	if state == nil {
		if CheckIOSUserspaceTunnel() {
			if err := closeLegacyIOSAgent(); err != nil {
				slog.Warn("failed to close legacy iOS tunnel agent", "error", err)
			}
		}
		return
	}
	activeIOSTunnel = nil
	if state.cancel != nil {
		state.cancel()
	}
	if state.updateDone != nil {
		// Wait for the update loop to finish its current UpdateTunnels call
		// before closing the manager: a tunnel published after Close would
		// leak along with its userspace listener port. Bound the wait because
		// parts of go-ios's handshake ignore ctx; after the timeout close the
		// manager anyway and log the possible leftover tunnel.
		select {
		case <-state.updateDone:
		case <-time.After(iosTunnelUpdateShutdownTimeout):
			slog.Warn("timed out waiting for iOS tunnel update loop; closing manager with update in flight",
				"timeout", iosTunnelUpdateShutdownTimeout)
		}
	}
	if state.manager != nil {
		if err := state.manager.Close(); err != nil {
			slog.Warn("failed to close iOS tunnel manager", "error", err)
		}
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	if err := state.server.Shutdown(ctx); err != nil {
		_ = state.server.Close()
	}
	cancel()
	<-state.done

	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		if !CheckIOSUserspaceTunnel() {
			return
		}
		time.Sleep(50 * time.Millisecond)
	}
	if err := closeLegacyIOSAgent(); err != nil {
		slog.Warn("failed to release iOS tunnel API port", "error", err)
	}
}

// iosSupportsUserspaceTunnel reports whether go-ios can create a userspace
// tunnel for the given iOS version. TunnelManager requires iOS > 17.4.0; older
// devices keep using plain usbmuxd connections.
func iosSupportsUserspaceTunnel(version string) bool {
	version = strings.TrimSpace(version)
	if version == "" {
		return false
	}
	parts := strings.Split(version, ".")
	major, err := strconv.Atoi(parts[0])
	if err != nil {
		return false
	}
	if major != 17 {
		return major > 17
	}
	if len(parts) < 2 {
		return false
	}
	minor, err := strconv.Atoi(parts[1])
	if err != nil {
		return false
	}
	if minor != 4 {
		return minor > 4
	}
	if len(parts) < 3 {
		return false
	}
	patch, err := strconv.Atoi(parts[2])
	if err != nil {
		return false
	}
	return patch > 0
}

// iosTunnelInfoMux serves the tunnel information HTTP API on ios.HttpApiPort,
// matching go-ios's agent endpoints. Unlike go-ios's ServeTunnelInfo it must
// never exit the host process on /shutdown.
func iosTunnelInfoMux(manager iosTunnelController, shutdown func()) http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("/health", func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet {
			w.WriteHeader(http.StatusMethodNotAllowed)
			return
		}
		w.WriteHeader(http.StatusOK)
	})
	mux.HandleFunc("/ready", func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet {
			w.WriteHeader(http.StatusMethodNotAllowed)
			return
		}
		if manager.FirstUpdateCompleted() {
			w.WriteHeader(http.StatusOK)
			return
		}
		w.WriteHeader(http.StatusServiceUnavailable)
	})
	mux.HandleFunc("/shutdown", func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet {
			w.WriteHeader(http.StatusMethodNotAllowed)
			return
		}
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte("shutting down..."))
		if shutdown != nil {
			go shutdown()
		}
	})
	mux.HandleFunc("/tunnel/", func(w http.ResponseWriter, r *http.Request) {
		udid := strings.TrimPrefix(r.URL.Path, "/tunnel/")
		if udid == "" {
			http.Error(w, "missing udid", http.StatusBadRequest)
			return
		}
		switch r.Method {
		case http.MethodGet:
			info, err := manager.FindTunnel(udid)
			if err != nil {
				http.Error(w, err.Error(), http.StatusInternalServerError)
				return
			}
			if info.Udid == "" {
				http.Error(w, tunnel.ErrTunnelNotFound.Error(), http.StatusNotFound)
				return
			}
			w.Header().Set("Content-Type", "application/json")
			if err := json.NewEncoder(w).Encode(info); err != nil {
				slog.Warn("failed to encode iOS tunnel info", "udid", udid, "error", err)
			}
		case http.MethodDelete:
			if err := manager.RemoveTunnel(r.Context(), udid); err != nil {
				if errors.Is(err, tunnel.ErrTunnelNotFound) {
					http.Error(w, err.Error(), http.StatusNotFound)
					return
				}
				http.Error(w, err.Error(), http.StatusInternalServerError)
				return
			}
			w.WriteHeader(http.StatusNoContent)
		default:
			w.WriteHeader(http.StatusMethodNotAllowed)
		}
	})
	mux.HandleFunc("/tunnels", func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet {
			w.WriteHeader(http.StatusMethodNotAllowed)
			return
		}
		tunnels, err := manager.ListTunnels()
		if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		if err := json.NewEncoder(w).Encode(tunnels); err != nil {
			slog.Warn("failed to encode iOS tunnels", "error", err)
		}
	})
	return mux
}

// CheckIOSUserspaceTunnelForDevice reports whether the tunnel API has a tunnel
// entry for the device.
func CheckIOSUserspaceTunnelForDevice(udid string) bool {
	info, err := tunnel.TunnelInfoForDevice(udid, ios.HttpApiHost(), ios.HttpApiPort())
	return err == nil && strings.TrimSpace(info.Address) != ""
}

// CheckIOSUserspaceTunnel checks if the iOS userspace tunnel API is listening.
func CheckIOSUserspaceTunnel() bool {
	conn, err := net.DialTimeout("tcp", net.JoinHostPort(ios.HttpApiHost(), strconv.Itoa(ios.HttpApiPort())), time.Second)
	if err != nil {
		return false
	}
	conn.Close()
	return true
}
