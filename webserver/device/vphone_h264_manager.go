package device

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/gorilla/websocket"
	"github.com/pkg/errors"
)

// Each vphone-vm process serves /v1/host/screen on its own host:port, so
// multiple running machines need distinct ports. uiautodev keeps a persistent
// per-machine port registry and can restart a machine with --api-listen when
// it detects a running machine that was started without it. Managed listeners
// only bind 127.0.0.1 and share a fixed local token.

const (
	vphoneManagedPortStart  = 41873
	vphoneManagedPortSearch = 2000
	vphoneRestartCooldown   = 30 * time.Second
	// vphone rejects shorter tokens (16-256 chars of A-Za-z0-9 - . _ ~).
	vphoneManagedAPIToken = "uiautodev-vphone-api"
)

var (
	vphoneConfigDirMu       sync.RWMutex
	vphoneConfigDirOverride string
)

// SetVPhoneConfigDir mirrors the server's configured state directory so the
// vphone endpoint registry stays next to the rest of uiautodev's state.
func SetVPhoneConfigDir(dir string) {
	vphoneConfigDirMu.Lock()
	defer vphoneConfigDirMu.Unlock()
	vphoneConfigDirOverride = dir
}

func vphoneConfigDir() string {
	vphoneConfigDirMu.RLock()
	dir := vphoneConfigDirOverride
	vphoneConfigDirMu.RUnlock()
	if dir != "" {
		return dir
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return os.TempDir()
	}
	return filepath.Join(home, ".config", "uiautodev")
}

type vphoneManagedEndpoint struct {
	Port int `json:"port"`
}

func (e vphoneManagedEndpoint) wsURL() string {
	return fmt.Sprintf("ws://127.0.0.1:%d/v1/host/screen", e.Port)
}

func (e vphoneManagedEndpoint) listenAddr() string {
	return fmt.Sprintf("127.0.0.1:%d", e.Port)
}

type vphoneEndpointRegistry struct {
	Machines map[string]vphoneManagedEndpoint `json:"machines"`
}

var vphoneRegistryMu sync.Mutex

func vphoneRegistryPath() string {
	return filepath.Join(vphoneConfigDir(), "vphone-api.json")
}

func loadVPhoneEndpointRegistry() (*vphoneEndpointRegistry, error) {
	registry := &vphoneEndpointRegistry{Machines: map[string]vphoneManagedEndpoint{}}
	data, err := os.ReadFile(vphoneRegistryPath())
	if os.IsNotExist(err) {
		return registry, nil
	}
	if err != nil {
		return nil, errors.Wrap(err, "read vphone API registry")
	}
	if len(strings.TrimSpace(string(data))) == 0 {
		return registry, nil
	}
	if err := json.Unmarshal(data, registry); err != nil {
		return nil, errors.Wrap(err, "parse vphone API registry")
	}
	if registry.Machines == nil {
		registry.Machines = map[string]vphoneManagedEndpoint{}
	}
	return registry, nil
}

func saveVPhoneEndpointRegistry(registry *vphoneEndpointRegistry) error {
	data, err := json.MarshalIndent(registry, "", "  ")
	if err != nil {
		return errors.Wrap(err, "encode vphone API registry")
	}
	dir := vphoneConfigDir()
	if err := os.MkdirAll(dir, 0700); err != nil {
		return errors.Wrap(err, "create vphone API registry dir")
	}
	tmp, err := os.CreateTemp(dir, "vphone-api-*.tmp")
	if err != nil {
		return errors.Wrap(err, "create vphone API registry temp file")
	}
	tmpPath := tmp.Name()
	defer os.Remove(tmpPath)
	if err := tmp.Chmod(0600); err != nil {
		tmp.Close()
		return errors.Wrap(err, "set vphone API registry permissions")
	}
	if _, err := tmp.Write(append(data, '\n')); err != nil {
		tmp.Close()
		return errors.Wrap(err, "write vphone API registry")
	}
	if err := tmp.Close(); err != nil {
		return errors.Wrap(err, "close vphone API registry")
	}
	if err := os.Rename(tmpPath, vphoneRegistryPath()); err != nil {
		return errors.Wrap(err, "replace vphone API registry")
	}
	return nil
}

func allocateVPhoneAPIPort(registry *vphoneEndpointRegistry) (int, error) {
	used := make(map[int]bool, len(registry.Machines))
	for _, endpoint := range registry.Machines {
		used[endpoint.Port] = true
	}
	for port := vphoneManagedPortStart; port < vphoneManagedPortStart+vphoneManagedPortSearch; port++ {
		if used[port] {
			continue
		}
		listener, err := net.Listen("tcp", fmt.Sprintf("127.0.0.1:%d", port))
		if err != nil {
			continue
		}
		listener.Close()
		return port, nil
	}
	return 0, fmt.Errorf("no free vphone API port in %d..%d", vphoneManagedPortStart, vphoneManagedPortStart+vphoneManagedPortSearch-1)
}

// vphoneManagedEndpointFor returns the persistent port assigned to a machine,
// allocating a free one on first use so several machines never share a listener.
func vphoneManagedEndpointFor(machine string) (vphoneManagedEndpoint, error) {
	vphoneRegistryMu.Lock()
	defer vphoneRegistryMu.Unlock()
	registry, err := loadVPhoneEndpointRegistry()
	if err != nil {
		return vphoneManagedEndpoint{}, err
	}
	if endpoint, ok := registry.Machines[machine]; ok && endpoint.Port > 0 {
		return endpoint, nil
	}
	port, err := allocateVPhoneAPIPort(registry)
	if err != nil {
		return vphoneManagedEndpoint{}, err
	}
	endpoint := vphoneManagedEndpoint{Port: port}
	registry.Machines[machine] = endpoint
	if err := saveVPhoneEndpointRegistry(registry); err != nil {
		return vphoneManagedEndpoint{}, err
	}
	return endpoint, nil
}

type vphoneRestartState struct {
	mu          sync.Mutex
	lastAttempt time.Time
	lastErr     string
}

var (
	vphoneRestartMu     sync.Mutex
	vphoneRestartStates = map[string]*vphoneRestartState{}
)

func vphoneRestartStateFor(machine string) *vphoneRestartState {
	vphoneRestartMu.Lock()
	defer vphoneRestartMu.Unlock()
	state, ok := vphoneRestartStates[machine]
	if !ok {
		state = &vphoneRestartState{}
		vphoneRestartStates[machine] = state
	}
	return state
}

func vphoneHostScreenReachable(ctx context.Context, wsURL, token string) bool {
	dialer := *websocket.DefaultDialer
	dialer.HandshakeTimeout = 2 * time.Second
	header := http.Header{}
	header.Set("Authorization", "Bearer "+token)
	dialCtx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	conn, resp, err := dialer.DialContext(dialCtx, wsURL, header)
	if err != nil {
		if resp != nil && resp.Body != nil {
			resp.Body.Close()
		}
		return false
	}
	conn.Close()
	return true
}

// vphoneRestartWithAPI restarts a running machine without the host API
// listener using its managed port. The restart is serialized per machine and
// kept independent of the request context so a browser leaving the page cannot
// leave a half-started VM behind.
func vphoneRestartWithAPI(ctx context.Context, udid, machine string, endpoint vphoneManagedEndpoint) error {
	state := vphoneRestartStateFor(machine)
	state.mu.Lock()
	defer state.mu.Unlock()

	if ctx.Err() != nil {
		return ctx.Err()
	}
	if vphoneHostScreenReachable(ctx, endpoint.wsURL(), vphoneManagedAPIToken) {
		return nil
	}
	if !vphoneSocketAlive(udid) {
		return errors.New("vphone machine is not running")
	}
	if !state.lastAttempt.IsZero() && time.Since(state.lastAttempt) < vphoneRestartCooldown {
		if state.lastErr != "" {
			return fmt.Errorf("vphone API restart cooling down: %s", state.lastErr)
		}
		return errors.New("vphone API restart cooling down")
	}
	cli := VPhoneCLIPath()
	if cli == "" {
		return errors.New("vphone-cli is not installed")
	}
	if ctx.Err() != nil {
		return ctx.Err()
	}
	state.lastAttempt = time.Now()

	var rootArgs []string
	if root := VPhoneLibraryRoot(); root != "" {
		rootArgs = []string{"--library-root", root}
	}
	restartCtx, cancel := context.WithTimeout(context.Background(), 120*time.Second)
	defer cancel()
	stopArgs := append([]string{"vm", "stop", machine, "--timeout", "10"}, rootArgs...)
	if _, err := execVPhoneCLI(restartCtx, stopArgs...); err != nil {
		state.lastErr = err.Error()
		return errors.Wrap(err, "stop vphone machine")
	}
	slog.Info("restarting vphone machine to enable host screen stream", "machine", machine, "address", endpoint.listenAddr())
	launchArgs := append([]string{"vm", "launch", machine, "--detach"}, rootArgs...)
	launchArgs = append(launchArgs, "--api-listen", endpoint.listenAddr())
	cmd := NewCommandContext(restartCtx, cli, launchArgs...)
	cmd.Env = append(os.Environ(), "VPHONE_API_TOKEN="+vphoneManagedAPIToken)
	var stderr strings.Builder
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		state.lastErr = strings.TrimSpace(stderr.String())
		if state.lastErr == "" {
			state.lastErr = err.Error()
		}
		return fmt.Errorf("launch vphone machine with API: %w: %s", err, state.lastErr)
	}
	state.lastErr = ""
	return nil
}
