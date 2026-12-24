package ios

import (
	"archive/zip"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/pkg/errors"
	"github.com/uiautodev/uiautodev/webserver/device/internal/core"
	"github.com/uiautodev/uiautodev/webserver/device/internal/executil"
)

// The prebuilt devicekit-ios XCUITest runner is pinned per release. It is
// downloaded on first use because the app bundle is too large to ship and is
// licensed under FSL-1.1 (see the README).
const (
	devicekitRunnerBundleID = "com.mobilenext.devicekit-iosUITests.xctrunner"
	devicekitRunnerAppName  = "devicekit-iosUITests-Runner.app"
	devicekitHealthTimeout  = 120 * time.Second
	simulatorToolTimeout    = 30 * time.Second
	simulatorInstallTimeout = 2 * time.Minute
	// simulatorLaunchFailureBackoff stops every tap/screenshot from retrying a
	// failed download or launch for a while.
	simulatorLaunchFailureBackoff = 30 * time.Second
	simulatorPortProbeTimeout     = 500 * time.Millisecond
)

var simulatorUUIDPattern = regexp.MustCompile(`^[0-9A-Fa-f]{8}-[0-9A-Fa-f]{4}-[0-9A-Fa-f]{4}-[0-9A-Fa-f]{4}-[0-9A-Fa-f]{12}$`)

// simulatorDevice is one simulator reported by `simctl list devices`.
type simulatorDevice struct {
	UDID                 string
	Name                 string
	Runtime              string
	DeviceTypeIdentifier string
}

// isSimulatorUDID reports whether a serial is a simulator UUID. Real devices
// use 24 or 40 hex characters without hyphens, so the dashed 36-character UUID
// cannot collide with one.
func isSimulatorUDID(udid string) bool {
	return simulatorUUIDPattern.MatchString(udid)
}

// IsSimulatorUDID reports whether a serial is an iOS simulator UUID.
func IsSimulatorUDID(udid string) bool {
	return isSimulatorUDID(udid)
}

// simctlDeviceList is the subset of `simctl list devices -j` we need.
type simctlDeviceList struct {
	Devices map[string][]simctlDevice `json:"devices"`
}

type simctlDevice struct {
	UDID                 string `json:"udid"`
	Name                 string `json:"name"`
	State                string `json:"state"`
	IsAvailable          *bool  `json:"isAvailable"`
	DeviceTypeIdentifier string `json:"deviceTypeIdentifier"`
}

// parseSimctlDeviceList keeps available, booted simulators. A missing
// isAvailable is treated as available, because older simctl versions omit it.
func parseSimctlDeviceList(data []byte) ([]simulatorDevice, error) {
	var list simctlDeviceList
	if err := json.Unmarshal(data, &list); err != nil {
		return nil, errors.Wrap(err, "parse simctl device list")
	}
	devices := make([]simulatorDevice, 0)
	for runtimeName, entries := range list.Devices {
		for _, entry := range entries {
			if entry.State != "Booted" {
				continue
			}
			if entry.IsAvailable != nil && !*entry.IsAvailable {
				continue
			}
			if !isSimulatorUDID(entry.UDID) {
				continue
			}
			devices = append(devices, simulatorDevice{
				UDID:                 entry.UDID,
				Name:                 entry.Name,
				Runtime:              runtimeName,
				DeviceTypeIdentifier: entry.DeviceTypeIdentifier,
			})
		}
	}
	sort.Slice(devices, func(i, j int) bool { return devices[i].UDID < devices[j].UDID })
	return devices, nil
}

// simctlDeviceTypeList is the subset of `simctl list devicetypes -j` needed
// to resolve a stable deviceTypeIdentifier to its hardware model identifier.
type simctlDeviceTypeList struct {
	DeviceTypes []simctlDeviceType `json:"devicetypes"`
}

type simctlDeviceType struct {
	Identifier      string `json:"identifier"`
	ModelIdentifier string `json:"modelIdentifier"`
}

func parseSimctlDeviceTypeList(data []byte) (map[string]string, error) {
	var list simctlDeviceTypeList
	if err := json.Unmarshal(data, &list); err != nil {
		return nil, errors.Wrap(err, "parse simctl device type list")
	}
	types := make(map[string]string, len(list.DeviceTypes))
	for _, entry := range list.DeviceTypes {
		identifier := strings.TrimSpace(entry.Identifier)
		modelIdentifier := strings.TrimSpace(entry.ModelIdentifier)
		if identifier == "" || modelIdentifier == "" {
			continue
		}
		types[identifier] = modelIdentifier
	}
	return types, nil
}

// simulatorsSupported reports whether the host can run iOS simulators.
func simulatorsSupported() bool {
	return runtime.GOOS == "darwin"
}

// runSimctl runs `xcrun simctl` and returns stdout. The combined error includes
// stderr so failures are actionable.
func runSimctl(ctx context.Context, args ...string) ([]byte, error) {
	if !simulatorsSupported() {
		return nil, errors.New("iOS simulators are only supported on macOS")
	}
	cmd := executil.NewCommandContext(ctx, "xcrun", append([]string{"simctl"}, args...)...)
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		detail := strings.TrimSpace(stderr.String())
		if detail == "" {
			detail = strings.TrimSpace(stdout.String())
		}
		return nil, fmt.Errorf("xcrun simctl %s: %w: %s", strings.Join(args, " "), err, detail)
	}
	return stdout.Bytes(), nil
}

const (
	// simulatorVersionLookupTimeout bounds the simctl call made while reading
	// device info; the full tool timeout stays available for device operations.
	simulatorVersionLookupTimeout = 3 * time.Second
	// simulatorDeviceListCacheTTL lets several simulators in one snapshot share
	// the same simctl listing.
	simulatorDeviceListCacheTTL = 5 * time.Second
)

type simulatorDeviceListCacheEntry struct {
	fetched time.Time
	devices []simulatorDevice
	err     error
}

var (
	simulatorDeviceListCacheMu   sync.Mutex
	simulatorDeviceListCache     *simulatorDeviceListCacheEntry
	simulatorDeviceListRefreshMu sync.Mutex
	simulatorDeviceLister        = func() ([]simulatorDevice, error) {
		return listBootedSimulatorsWithTimeout(simulatorVersionLookupTimeout)
	}
)

// listBootedSimulators returns the booted, available simulators. It is empty on
// non-macOS hosts and when xcrun is not installed.
func listBootedSimulators() ([]simulatorDevice, error) {
	return listBootedSimulatorsWithTimeout(simulatorToolTimeout)
}

// listBootedSimulatorsWithTimeout runs simctl with a caller-chosen deadline.
func listBootedSimulatorsWithTimeout(timeout time.Duration) ([]simulatorDevice, error) {
	if !simulatorsSupported() {
		return []simulatorDevice{}, nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
	output, err := runSimctl(ctx, "list", "devices", "-j")
	if err != nil {
		return nil, err
	}
	return parseSimctlDeviceList(output)
}

// listBootedSimulatorsCached returns a short-lived cached simctl listing so
// Info() does not spawn xcrun once per simulator on every request.
func listBootedSimulatorsCached() ([]simulatorDevice, error) {
	simulatorDeviceListCacheMu.Lock()
	if entry := simulatorDeviceListCache; entry != nil && time.Since(entry.fetched) < simulatorDeviceListCacheTTL {
		devices, err := entry.devices, entry.err
		simulatorDeviceListCacheMu.Unlock()
		return devices, err
	}
	simulatorDeviceListCacheMu.Unlock()

	simulatorDeviceListRefreshMu.Lock()
	defer simulatorDeviceListRefreshMu.Unlock()
	simulatorDeviceListCacheMu.Lock()
	if entry := simulatorDeviceListCache; entry != nil && time.Since(entry.fetched) < simulatorDeviceListCacheTTL {
		devices, err := entry.devices, entry.err
		simulatorDeviceListCacheMu.Unlock()
		return devices, err
	}
	simulatorDeviceListCacheMu.Unlock()

	devices, err := simulatorDeviceLister()
	simulatorDeviceListCacheMu.Lock()
	simulatorDeviceListCache = &simulatorDeviceListCacheEntry{fetched: time.Now(), devices: devices, err: err}
	simulatorDeviceListCacheMu.Unlock()
	return devices, err
}

const simulatorDeviceTypeCacheTTL = 5 * time.Minute

type simulatorDeviceTypeCacheEntry struct {
	fetched time.Time
	types   map[string]string
	err     error
}

var (
	simulatorDeviceTypeCacheMu   sync.Mutex
	simulatorDeviceTypeCache     *simulatorDeviceTypeCacheEntry
	simulatorDeviceTypeRefreshMu sync.Mutex
	simulatorDeviceTypeLister    = func() (map[string]string, error) {
		return listSimulatorDeviceTypesWithTimeout(simulatorVersionLookupTimeout)
	}
)

func listSimulatorDeviceTypesWithTimeout(timeout time.Duration) (map[string]string, error) {
	if !simulatorsSupported() {
		return map[string]string{}, nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
	output, err := runSimctl(ctx, "list", "devicetypes", "-j")
	if err != nil {
		return nil, err
	}
	return parseSimctlDeviceTypeList(output)
}

// listSimulatorDeviceTypesCached caches the device type table so Info() does
// not spawn simctl once per simulator on every request.
func listSimulatorDeviceTypesCached() (map[string]string, error) {
	simulatorDeviceTypeCacheMu.Lock()
	if entry := simulatorDeviceTypeCache; entry != nil && time.Since(entry.fetched) < simulatorDeviceTypeCacheTTL {
		types, err := entry.types, entry.err
		simulatorDeviceTypeCacheMu.Unlock()
		return types, err
	}
	simulatorDeviceTypeCacheMu.Unlock()

	simulatorDeviceTypeRefreshMu.Lock()
	defer simulatorDeviceTypeRefreshMu.Unlock()
	simulatorDeviceTypeCacheMu.Lock()
	if entry := simulatorDeviceTypeCache; entry != nil && time.Since(entry.fetched) < simulatorDeviceTypeCacheTTL {
		types, err := entry.types, entry.err
		simulatorDeviceTypeCacheMu.Unlock()
		return types, err
	}
	simulatorDeviceTypeCacheMu.Unlock()

	types, err := simulatorDeviceTypeLister()
	simulatorDeviceTypeCacheMu.Lock()
	simulatorDeviceTypeCache = &simulatorDeviceTypeCacheEntry{fetched: time.Now(), types: types, err: err}
	simulatorDeviceTypeCacheMu.Unlock()
	return types, err
}

// bootedSimulatorUDIDs is the sorted UDID list used to hand out ports.
func bootedSimulatorUDIDs() []string {
	devices, err := listBootedSimulators()
	if err != nil {
		slog.Debug("list booted iOS simulators failed", "error", err)
		return nil
	}
	udids := make([]string, len(devices))
	for i, device := range devices {
		udids[i] = device.UDID
	}
	return udids
}

// assignSimulatorPort returns the JSON-RPC/MJPEG port for a simulator. An
// explicit per-device port wins; otherwise simulators take consecutive ports
// from DefaultWDAPort in UDID order, so several booted simulators never share
// one and the port stays stable across requests.
func assignSimulatorPort(udid string, configured int, booted []string) int {
	if configured >= 1 && configured <= 65535 {
		return configured
	}
	sorted := append([]string(nil), booted...)
	sort.Strings(sorted)
	for i, candidate := range sorted {
		if candidate == udid {
			return DefaultWDAPort + i
		}
	}
	return DefaultWDAPort
}

var (
	simulatorPortsMu sync.Mutex
	simulatorPorts   = map[string]int{}
	// simulatorRunnerConfirmations marks a simulator whose runner this process
	// started on the stored port, so later requests can trust /health without
	// terminating and relaunching it.
	simulatorRunnerConfirmations sync.Map // udid -> int
	// simulatorLaunchFailures stores a short backoff after a failed download or
	// launch, keyed by simulator UDID.
	simulatorLaunchFailures sync.Map // udid -> time.Time
)

// cachedSimulatorPort returns the port already assigned to a simulator in this
// process. NewIOSDevice runs on every interaction, so it must not spawn simctl
// just to recompute a port that is already known.
func cachedSimulatorPort(udid string) (int, bool) {
	simulatorPortsMu.Lock()
	defer simulatorPortsMu.Unlock()
	port, ok := simulatorPorts[udid]
	return port, ok
}

// simulatorPort assigns a simulator its port once and keeps it for the life of
// the process. Without the cache, booting another simulator whose UDID sorts
// earlier would shift every port and make two runners collide.
func simulatorPort(udid string, configured int, booted []string) int {
	if configured >= 1 && configured <= 65535 {
		return configured
	}
	simulatorPortsMu.Lock()
	defer simulatorPortsMu.Unlock()
	if port, ok := simulatorPorts[udid]; ok {
		return port
	}
	port := assignSimulatorPort(udid, 0, booted)
	port = firstUnassignedPortLocked(port)
	simulatorPorts[udid] = port
	return port
}

// nextSimulatorPort moves a simulator past a port that is already in use by
// another process, keeping the assignments of other simulators intact.
func nextSimulatorPort(udid string) int {
	simulatorPortsMu.Lock()
	defer simulatorPortsMu.Unlock()
	port := simulatorPorts[udid] + 1
	if port < DefaultWDAPort {
		port = DefaultWDAPort
	}
	port = firstUnassignedPortLocked(port)
	simulatorPorts[udid] = port
	return port
}

// firstUnassignedPortLocked walks forward to a port no simulator in this
// process uses. Callers must hold simulatorPortsMu.
func firstUnassignedPortLocked(port int) int {
	used := make(map[int]bool, len(simulatorPorts))
	for _, assigned := range simulatorPorts {
		used[assigned] = true
	}
	for used[port] {
		port++
	}
	return port
}

// mergeIOSSerials merges secondary UDIDs (simulators and vphone machines) into
// the usbmuxd device list, preserving order and removing duplicates.
func mergeIOSSerials(physical, additional []string) []string {
	serials := make([]string, 0, len(physical)+len(additional))
	seen := make(map[string]bool, len(physical)+len(additional))
	for _, serial := range append(append([]string(nil), physical...), additional...) {
		if serial == "" || seen[serial] {
			continue
		}
		seen[serial] = true
		serials = append(serials, serial)
	}
	return serials
}

var devicekitDownloadMu sync.Mutex

// ensureDevicekitRunner returns the local path to the pinned simulator runner,
// downloading and extracting it once per version.
func ensureDevicekitRunner() (string, error) {
	dir := devicekitCacheDir(devicekitTargetSimulator)
	appPath := filepath.Join(dir, devicekitRunnerAppName)
	if info, err := os.Stat(filepath.Join(appPath, "Info.plist")); err == nil && !info.IsDir() {
		return appPath, nil
	}

	devicekitDownloadMu.Lock()
	defer devicekitDownloadMu.Unlock()
	// Another request may have finished the download while we waited.
	if info, err := os.Stat(filepath.Join(appPath, "Info.plist")); err == nil && !info.IsDir() {
		return appPath, nil
	}

	if err := os.MkdirAll(dir, 0755); err != nil {
		return "", fmt.Errorf("create devicekit cache dir: %w", err)
	}
	urls, err := devicekitDownloadURLs(devicekitTargetSimulator, runtime.GOARCH)
	if err != nil {
		return "", err
	}
	asset, err := devicekitAssetFor(devicekitTargetSimulator, runtime.GOARCH)
	if err != nil {
		return "", err
	}
	ctx, cancel := context.WithTimeout(context.Background(), devicekitDownloadTimeout)
	defer cancel()
	zipPath, err := downloadDevicekitRunner(ctx, urls, dir, asset)
	if err != nil {
		return "", err
	}
	defer os.Remove(zipPath)

	tmpDir, err := os.MkdirTemp(dir, ".extract-*")
	if err != nil {
		return "", fmt.Errorf("create devicekit extract dir: %w", err)
	}
	defer os.RemoveAll(tmpDir)
	if err := extractDevicekitRunner(zipPath, tmpDir); err != nil {
		return "", err
	}
	if err := os.RemoveAll(appPath); err != nil {
		return "", fmt.Errorf("replace devicekit runner: %w", err)
	}
	if err := os.Rename(filepath.Join(tmpDir, devicekitRunnerAppName), appPath); err != nil {
		return "", fmt.Errorf("install devicekit runner: %w", err)
	}
	slog.Info("devicekit simulator runner ready", "path", appPath)
	return appPath, nil
}

// extractDevicekitRunner extracts only the runner app from the release zip,
// rejecting entries that would escape destDir.
func extractDevicekitRunner(zipPath, destDir string) error {
	reader, err := zip.OpenReader(zipPath)
	if err != nil {
		return fmt.Errorf("open devicekit zip: %w", err)
	}
	defer reader.Close()

	root := devicekitRunnerAppName + "/"
	destRoot := filepath.Clean(destDir) + string(os.PathSeparator)
	foundInfo := false
	for _, file := range reader.File {
		if file.Name != root && !strings.HasPrefix(file.Name, root) {
			continue
		}
		if strings.Contains(file.Name, "..") {
			return fmt.Errorf("devicekit zip contains an unsafe path %q", file.Name)
		}
		target := filepath.Join(destDir, filepath.FromSlash(file.Name))
		if !strings.HasPrefix(filepath.Clean(target)+string(os.PathSeparator), destRoot) {
			return fmt.Errorf("devicekit zip entry %q escapes the destination", file.Name)
		}
		if file.FileInfo().IsDir() {
			if err := os.MkdirAll(target, 0755); err != nil {
				return fmt.Errorf("create devicekit dir: %w", err)
			}
			continue
		}
		if err := os.MkdirAll(filepath.Dir(target), 0755); err != nil {
			return fmt.Errorf("create devicekit dir: %w", err)
		}
		src, err := file.Open()
		if err != nil {
			return fmt.Errorf("open devicekit zip entry: %w", err)
		}
		mode := file.Mode().Perm()
		if mode == 0 {
			mode = 0644
		}
		dst, err := os.OpenFile(target, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, mode)
		if err != nil {
			src.Close()
			return fmt.Errorf("create devicekit file: %w", err)
		}
		_, copyErr := io.Copy(dst, src)
		src.Close()
		if closeErr := dst.Close(); copyErr == nil {
			copyErr = closeErr
		}
		if copyErr != nil {
			return fmt.Errorf("extract devicekit file: %w", copyErr)
		}
		if filepath.Base(target) == "Info.plist" && filepath.Dir(target) == filepath.Join(destDir, devicekitRunnerAppName) {
			foundInfo = true
		}
	}
	if !foundInfo {
		return fmt.Errorf("devicekit zip does not contain %s", devicekitRunnerAppName)
	}
	return nil
}

// terminateSimulatorRunner stops the runner on one simulator. The error is
// ignored because it is often not running.
func terminateSimulatorRunner(udid string) {
	if !simulatorsSupported() {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), simulatorToolTimeout)
	defer cancel()
	_, _ = runSimctl(ctx, "terminate", udid, devicekitRunnerBundleID)
}

// simulatorPortOccupied reports whether anything listens on the loopback port.
// It deliberately does not require a devicekit /health response: a foreign
// process on the assigned port must be detected before launching, otherwise the
// runner cannot bind and the health wait runs until it times out.
func simulatorPortOccupied(port int) bool {
	conn, err := net.DialTimeout("tcp", fmt.Sprintf("127.0.0.1:%d", port), simulatorPortProbeTimeout)
	if err != nil {
		return false
	}
	conn.Close()
	return true
}

// waitSimulatorPortFree gives a terminated runner a moment to close its
// listener, so a restart keeps its assigned port instead of walking upward.
func waitSimulatorPortFree(port int, timeout time.Duration) bool {
	deadline := time.Now().Add(timeout)
	for {
		if !simulatorPortOccupied(port) {
			return true
		}
		if time.Now().After(deadline) {
			return false
		}
		time.Sleep(100 * time.Millisecond)
	}
}

// devicekitHealthy reports whether the runner answers its health check.
func devicekitHealthy(port int) bool {
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, fmt.Sprintf("http://127.0.0.1:%d/health", port), nil)
	if err != nil {
		return false
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return false
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return false
	}
	body, _ := io.ReadAll(io.LimitReader(resp.Body, 16))
	return strings.TrimSpace(string(body)) == "OK"
}

// simulatorRunnerInstalled reports whether the pinned runner version is
// already installed on the simulator, so a normal restart can skip the install.
func simulatorRunnerInstalled(udid string) bool {
	if !simulatorsSupported() {
		return false
	}
	ctx, cancel := context.WithTimeout(context.Background(), simulatorToolTimeout)
	defer cancel()
	output, err := runSimctl(ctx, "get_app_container", udid, devicekitRunnerBundleID)
	if err != nil {
		return false
	}
	infoPlist := filepath.Join(strings.TrimSpace(string(output)), "Info.plist")
	cmd := executil.NewCommandContext(ctx, "plutil", "-extract", "CFBundleShortVersionString", "raw", infoPlist)
	version, err := cmd.Output()
	if err != nil {
		return false
	}
	return strings.TrimSpace(string(version)) == devicekitVersion
}

// launchSimulatorRunner installs the pinned runner on the simulator and starts
// it on port, then waits for the health endpoint. An already installed pinned
// version is reused.
func launchSimulatorRunner(udid string, port int) error {
	if !simulatorsSupported() {
		return errors.New("iOS simulators are only supported on macOS")
	}

	// A running runner keeps its old port; stop it so the launch below takes
	// effect. The error is ignored because it may not be running.
	terminateSimulatorRunner(udid)
	if !simulatorRunnerInstalled(udid) {
		// The first download can take minutes on a mirror. It has its own
		// timeout, and install/launch/health must start counting only after it
		// returns, or a slow download leaves an already-expired install context.
		appPath, err := ensureDevicekitRunner()
		if err != nil {
			return err
		}
		installCtx, installCancel := context.WithTimeout(context.Background(), simulatorInstallTimeout)
		defer installCancel()
		if _, err := runSimctl(installCtx, "install", udid, appPath); err != nil {
			return errors.Wrap(err, "install devicekit runner")
		}
	}

	launchCtx, launchCancel := context.WithTimeout(context.Background(), simulatorToolTimeout)
	defer launchCancel()
	cmd := executil.NewCommandContext(launchCtx, "xcrun", "simctl", "launch", udid, devicekitRunnerBundleID)
	cmd.Env = append(os.Environ(), fmt.Sprintf("SIMCTL_CHILD_DEVICEKIT_LISTEN_PORT=%d", port))
	if output, err := cmd.CombinedOutput(); err != nil {
		return fmt.Errorf("launch devicekit runner: %w: %s", err, strings.TrimSpace(string(output)))
	}

	deadline := time.Now().Add(devicekitHealthTimeout)
	for time.Now().Before(deadline) {
		if devicekitHealthy(port) {
			return nil
		}
		time.Sleep(500 * time.Millisecond)
	}
	return fmt.Errorf("devicekit runner did not become healthy on port %d within %s", port, devicekitHealthTimeout)
}

// simulatorApp is the subset of a `simctl listapps` entry we need.
type simulatorApp struct {
	ApplicationType string `json:"ApplicationType"`
}

// parseSimulatorAppList filters simctl listapps JSON by scope. The map key is
// the bundle identifier.
func parseSimulatorAppList(data []byte, scope core.AppScope) ([]string, error) {
	if !scope.Valid() {
		return nil, fmt.Errorf("invalid app scope: %s", scope)
	}
	var entries map[string]simulatorApp
	if err := json.Unmarshal(data, &entries); err != nil {
		return nil, errors.Wrap(err, "parse simctl listapps")
	}
	apps := make([]string, 0, len(entries))
	for bundleID, app := range entries {
		if !iosBundleIDPattern.MatchString(bundleID) {
			continue
		}
		switch scope {
		case core.AppScopeUser:
			if app.ApplicationType != "User" {
				continue
			}
		case core.AppScopeSystem:
			if app.ApplicationType != "System" {
				continue
			}
		}
		apps = append(apps, bundleID)
	}
	sort.Strings(apps)
	return apps, nil
}

// listSimulatorApps lists installed simulator apps via simctl. simctl prints an
// ASCII plist, which plutil converts to the JSON parsed below.
func (d *IOSDevice) listSimulatorApps(scope core.AppScope) ([]string, error) {
	if !scope.Valid() {
		return nil, fmt.Errorf("invalid app scope: %s", scope)
	}
	ctx, cancel := context.WithTimeout(context.Background(), simulatorToolTimeout)
	defer cancel()
	output, err := runSimctl(ctx, "listapps", d.udid)
	if err != nil {
		return nil, errors.Wrap(err, "list simulator apps")
	}

	cmd := executil.NewCommandContext(ctx, "plutil", "-convert", "json", "-o", "-", "-")
	cmd.Stdin = bytes.NewReader(output)
	jsonOutput, err := cmd.Output()
	if err != nil {
		return nil, errors.Wrap(err, "convert simulator app list")
	}
	return parseSimulatorAppList(jsonOutput, scope)
}
