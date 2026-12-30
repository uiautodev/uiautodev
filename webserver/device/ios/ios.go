package ios

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"image"
	"image/jpeg"
	"image/png"
	"io"
	"log/slog"
	"net"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/danielpaulus/go-ios/ios"
	"github.com/danielpaulus/go-ios/ios/instruments"
	"github.com/danielpaulus/go-ios/ios/tunnel"
	"github.com/gorilla/websocket"
	"github.com/pkg/errors"
	"github.com/uiautodev/uiautodev/webserver/device/internal/core"
	"github.com/uiautodev/uiautodev/webserver/device/internal/mjpeg"
	"github.com/uiautodev/uiautodev/webserver/device/ios/iosnative"
)

// Default WebDriverAgent settings. They can be overridden per device through
// SetIOSConfigResolver (backed by the app config).
const (
	DefaultWDAPort      = 8100
	DefaultWDAMJPEGPort = 9100
	DefaultWDABundleID  = "com.facebook.WebDriverAgentRunner.xctrunner"
)

// IOSConfig holds the overridable WebDriverAgent settings for a device.
type IOSConfig struct {
	WDA      int
	MJPEG    int
	BundleID string
	// WDAConfigured reports whether WDA was explicitly set. Simulators use it
	// to tell a real port override from the shared WebDriverAgent default.
	WDAConfigured bool
}

var (
	iosConfigMu       sync.RWMutex
	iosConfigResolver func(udid string) IOSConfig
)

// SetIOSConfigResolver registers the callback used to look up per-device WDA
// settings. Passing nil restores the defaults.
func SetIOSConfigResolver(fn func(udid string) IOSConfig) {
	iosConfigMu.Lock()
	defer iosConfigMu.Unlock()
	iosConfigResolver = fn
}

// resolveIOSConfig returns the configured WDA settings for a device, falling
// back to the defaults for missing or out-of-range values.
func resolveIOSConfig(udid string) IOSConfig {
	cfg := IOSConfig{
		WDA:      DefaultWDAPort,
		MJPEG:    DefaultWDAMJPEGPort,
		BundleID: DefaultWDABundleID,
	}
	iosConfigMu.RLock()
	fn := iosConfigResolver
	iosConfigMu.RUnlock()
	if fn == nil {
		return cfg
	}
	configured := fn(udid)
	if configured.WDA >= 1 && configured.WDA <= 65535 {
		cfg.WDA = configured.WDA
		cfg.WDAConfigured = true
	}
	if configured.MJPEG >= 1 && configured.MJPEG <= 65535 {
		cfg.MJPEG = configured.MJPEG
	}
	if configured.BundleID != "" {
		cfg.BundleID = configured.BundleID
	}
	return cfg
}

// getDeviceWithRsdProvider attempts to get a device with RSD provider for iOS 17+
// Call EnsureIOSUserspaceTunnelForDevice first so the tunnel is running.
func getDeviceWithRsdProvider(udid string) (ios.DeviceEntry, error) {
	device, err := ios.GetDevice(udid)
	if err != nil {
		return device, err
	}

	// If device already has RSD provider, return it
	if device.Rsd != nil {
		return device, nil
	}

	// Try to get tunnel info for RSD
	tunnelInfoHost := ios.HttpApiHost()
	tunnelInfoPort := ios.HttpApiPort()

	info, err := tunnel.TunnelInfoForDevice(device.Properties.SerialNumber, tunnelInfoHost, tunnelInfoPort)
	if err != nil {
		slog.Debug("Failed to get tunnel info", "device", udid, "error", err, "note", "device may not need RSD")
		return device, nil
	}

	slog.Debug("Got tunnel info", "address", info.Address, "rsdPort", info.RsdPort)
	if info.UserspaceTUN {
		device.UserspaceTUN = true
		device.UserspaceTUNHost = tunnelInfoHost
		device.UserspaceTUNPort = info.UserspaceTUNPort
	}

	// Create RSD service connection
	rsdService, err := ios.NewWithAddrPortDevice(info.Address, info.RsdPort, device)
	if err != nil {
		return device, fmt.Errorf("could not connect to RSD: %w", err)
	}
	defer rsdService.Close()

	// Handshake to get RSD provider
	rsdProvider, err := rsdService.Handshake()
	if err != nil {
		return device, fmt.Errorf("RSD handshake failed: %w", err)
	}

	// Get device with RSD provider
	device1, err := ios.GetDeviceWithAddress(udid, info.Address, rsdProvider)
	if err != nil {
		return device, fmt.Errorf("failed to get device with RSD provider: %w", err)
	}

	// Copy UserspaceTUN info
	device1.UserspaceTUN = device.UserspaceTUN
	device1.UserspaceTUNHost = device.UserspaceTUNHost
	device1.UserspaceTUNPort = device.UserspaceTUNPort

	slog.Debug("Device with RSD provider created successfully")
	return device1, nil
}

// IOSDeviceManager implements DeviceEnumerator for iOS devices
type IOSDeviceManager struct{}

// ListSerials returns a list of iOS device serial numbers, including booted
// simulators and running vphone machines. Neither simulators nor vphone
// machines need to appear on usbmuxd, so a failure there is not fatal when the
// host still has either to offer.
func (m *IOSDeviceManager) ListSerials() ([]string, error) {
	physical := make([]string, 0)
	result, err := ios.ListDevices()
	if err != nil {
		slog.Debug("list usbmuxd iOS devices failed", "error", err)
	} else {
		for _, device := range result.DeviceList {
			physical = append(physical, device.Properties.SerialNumber)
		}
	}

	additional := make([]string, 0)
	booted, simErr := listBootedSimulators()
	if simErr != nil {
		slog.Debug("list booted iOS simulators failed", "error", simErr)
	} else {
		for _, simulator := range booted {
			additional = append(additional, simulator.UDID)
		}
	}

	vphones, vphoneErr := listRunningVPhoneSerials(context.Background())
	if vphoneErr != nil {
		slog.Debug("list running vphone machines failed", "error", vphoneErr)
	}
	additional = append(additional, vphones...)

	if err != nil && len(additional) == 0 {
		return nil, err
	}
	return mergeIOSSerials(physical, additional), nil
}

type IOSDevice struct {
	udid          string
	simulator     bool
	vphone        bool
	wdaConfigured bool
	wdaPort       int
	mjpegPort     int
	wdaBundle     string
	wdaClient     *WDAClient
	devicekit     *devicekitClient
	nativeCtl     iosnative.NativeControl

	// connectMu guards the local forwarding listener created for /connect and
	// the client/backend connections it proxies.
	connectMu       sync.Mutex
	connectListener net.Listener
	connectClients  map[net.Conn]struct{}
	// connectBackendPort snapshots wdaPort when the listener is created so
	// forwarding goroutines never read a port concurrently reassigned by
	// ensureSimulatorRunner.
	connectBackendPort int
}

func NewIOSDevice(udid string) *IOSDevice {
	cfg := resolveIOSConfig(udid)
	device := &IOSDevice{udid: udid, wdaPort: cfg.WDA, mjpegPort: cfg.MJPEG, wdaBundle: cfg.BundleID}
	if isSimulatorUDID(udid) {
		device.simulator = true
		device.wdaConfigured = cfg.WDAConfigured
		switch {
		case device.wdaConfigured:
			device.wdaPort = cfg.WDA
		default:
			// NewIOSDevice runs for every tap, screenshot and UI-tree request.
			// Use the port already assigned in this process; only the first
			// request needs the simctl device list.
			port, ok := cachedSimulatorPort(udid)
			if !ok {
				port = simulatorPort(udid, 0, bootedSimulatorUDIDs())
			}
			device.wdaPort = port
		}
		// The runner serves JSON-RPC and MJPEG on the same listener.
		device.mjpegPort = device.wdaPort
		return device
	}
	// vphone virtual iPhones serve automation through their machine socket;
	// they have no WebDriverAgent and need no port.
	if IsVPhoneDevice(udid) {
		device.vphone = true
	}
	return device
}

func (d *IOSDevice) wdaURL() string {
	return fmt.Sprintf("http://localhost:%d", d.wdaPort)
}

func (d *IOSDevice) Info() core.DeviceInfo {
	props := map[string]interface{}{
		"udid":    d.udid,
		"serial":  d.udid,
		"recents": true,
		// "name": deviceName,
	}
	if d.simulator {
		props["simulator"] = true
		props["power_button"] = true
		if productType := simulatorProductType(d.udid); productType != "" {
			props["product_type"] = productType
			props["model"] = iosModelName(productType)
		}
		if version := simulatorOSVersion(d.udid); version != "" {
			props["os_version"] = version
		}
	}
	if d.vphone {
		props = vphoneInfoProps(d.udid)
	} else if !d.simulator {
		info := physicalIOSInfo(d.udid)
		if info.productType != "" {
			props["product_type"] = info.productType
			props["model"] = iosModelName(info.productType)
		}
		if info.version != "" {
			props["os_version"] = info.version
		}
		if d.udid != "" && iosMajorVersion(info.version) >= iosnative.NativeControlMinMajorVersion {
			props["stream_touch"] = true
			props["power_button"] = true
		}
	}
	kind := core.DeviceKindPhysical
	if d.vphone {
		kind = core.DeviceKindVPhone
	} else if d.simulator {
		kind = core.DeviceKindSimulator
	}
	return core.DeviceInfo{
		Platform:   "ios",
		DeviceType: kind,
		ID:         "i-" + d.udid,
		Props:      props,
		Disabled:   false,
	}
}

const iosOSVersionCacheTTL = time.Minute

type iosOSVersionCacheEntry struct {
	version string
	expires time.Time
}

type iosOSVersionCall struct {
	done    chan struct{}
	version string
}

var (
	iosOSVersionCacheMu  sync.Mutex
	iosOSVersionCache    = map[string]iosOSVersionCacheEntry{}
	iosOSVersionInflight = map[string]*iosOSVersionCall{}
)

// cachedIOSVersion caches device version lookups per UDID. Info() is called
// from device detail, MCP and cluster snapshots, so uncached device I/O would
// repeat on every request and pile up when a device is slow.
func cachedIOSVersion(key string, lookup func() string) string {
	now := time.Now()
	iosOSVersionCacheMu.Lock()
	if entry, ok := iosOSVersionCache[key]; ok && now.Before(entry.expires) {
		version := entry.version
		iosOSVersionCacheMu.Unlock()
		return version
	}
	if call, ok := iosOSVersionInflight[key]; ok {
		iosOSVersionCacheMu.Unlock()
		<-call.done
		return call.version
	}
	call := &iosOSVersionCall{done: make(chan struct{})}
	iosOSVersionInflight[key] = call
	iosOSVersionCacheMu.Unlock()

	version := lookup()

	call.version = version
	iosOSVersionCacheMu.Lock()
	iosOSVersionCache[key] = iosOSVersionCacheEntry{version: version, expires: time.Now().Add(iosOSVersionCacheTTL)}
	delete(iosOSVersionInflight, key)
	iosOSVersionCacheMu.Unlock()
	close(call.done)
	return version
}

type iosPhysicalInfo struct {
	productType string
	version     string
}

// iosPhysicalInfoLookup reads ProductType and ProductVersion from one lockdown
// query. It is a variable so tests can stub the device connection.
var iosPhysicalInfoLookup = lookupIOSPhysicalInfo

// iosPhysicalInfoTimeout bounds the lockdown lookup because go-ios does not
// support context cancellation or socket read deadlines.
var iosPhysicalInfoTimeout = 2 * time.Second

// lookupIOSPhysicalInfo returns the hardware product identifier and OS version
// of a physical iOS device from a single lockdown query.
func lookupIOSPhysicalInfo(udid string) iosPhysicalInfo {
	device, err := ios.GetDevice(udid)
	if err != nil {
		return iosPhysicalInfo{}
	}
	values, err := ios.GetValues(device)
	if err != nil {
		return iosPhysicalInfo{}
	}
	return iosPhysicalInfo{
		productType: strings.TrimSpace(values.Value.ProductType),
		version:     strings.TrimSpace(values.Value.ProductVersion),
	}
}

// lookupPhysicalIOSInfoTimed runs the lockdown lookup under the timeout because
// go-ios does not support context cancellation or socket read deadlines.
func lookupPhysicalIOSInfoTimed(udid string) iosPhysicalInfo {
	result := make(chan iosPhysicalInfo, 1)
	lookup := iosPhysicalInfoLookup
	go func() {
		result <- lookup(udid)
	}()
	timer := time.NewTimer(iosPhysicalInfoTimeout)
	defer timer.Stop()
	select {
	case info := <-result:
		return info
	case <-timer.C:
		slog.Warn("iOS lockdown info lookup timed out", "udid", udid)
		return iosPhysicalInfo{}
	}
}

type iosPhysicalInfoCacheEntry struct {
	info    iosPhysicalInfo
	expires time.Time
}

type iosPhysicalInfoCall struct {
	done chan struct{}
	info iosPhysicalInfo
}

var (
	iosPhysicalInfoCacheMu  sync.Mutex
	iosPhysicalInfoCache    = map[string]iosPhysicalInfoCacheEntry{}
	iosPhysicalInfoInflight = map[string]*iosPhysicalInfoCall{}
)

// cachedPhysicalIOSInfo caches ProductType and ProductVersion together so a
// cold Info() request makes one lockdown query instead of two serial ones.
func cachedPhysicalIOSInfo(udid string) iosPhysicalInfo {
	now := time.Now()
	iosPhysicalInfoCacheMu.Lock()
	if entry, ok := iosPhysicalInfoCache[udid]; ok && now.Before(entry.expires) {
		info := entry.info
		iosPhysicalInfoCacheMu.Unlock()
		return info
	}
	if call, ok := iosPhysicalInfoInflight[udid]; ok {
		iosPhysicalInfoCacheMu.Unlock()
		<-call.done
		return call.info
	}
	call := &iosPhysicalInfoCall{done: make(chan struct{})}
	iosPhysicalInfoInflight[udid] = call
	iosPhysicalInfoCacheMu.Unlock()

	info := lookupPhysicalIOSInfoTimed(udid)

	call.info = info
	iosPhysicalInfoCacheMu.Lock()
	iosPhysicalInfoCache[udid] = iosPhysicalInfoCacheEntry{info: info, expires: time.Now().Add(iosOSVersionCacheTTL)}
	delete(iosPhysicalInfoInflight, udid)
	iosPhysicalInfoCacheMu.Unlock()
	close(call.done)
	return info
}

// physicalIOSInfo returns the cached lockdown info of a physical iOS device.
func physicalIOSInfo(udid string) iosPhysicalInfo {
	return cachedPhysicalIOSInfo(udid)
}

// physicalIOSVersion returns the cached OS version of a physical iOS device.
func physicalIOSVersion(udid string) string {
	return physicalIOSInfo(udid).version
}

func rememberPhysicalIOSInfo(udid string, info iosPhysicalInfo) {
	if info.productType == "" && iosMajorVersion(info.version) == 0 {
		return
	}
	iosPhysicalInfoCacheMu.Lock()
	iosPhysicalInfoCache[udid] = iosPhysicalInfoCacheEntry{
		info:    info,
		expires: time.Now().Add(iosOSVersionCacheTTL),
	}
	iosPhysicalInfoCacheMu.Unlock()
}

// simulatorProductType finds the hardware product identifier of a booted
// simulator from simctl's stable device type identifier, never from the
// user-editable device name.
func simulatorProductType(udid string) string {
	return cachedIOSVersion("simulator-product-type:"+udid, func() string {
		devices, err := listBootedSimulatorsCached()
		if err != nil {
			return ""
		}
		for _, simulator := range devices {
			if simulator.UDID != udid {
				continue
			}
			types, err := listSimulatorDeviceTypesCached()
			if err != nil {
				return ""
			}
			return strings.TrimSpace(types[simulator.DeviceTypeIdentifier])
		}
		return ""
	})
}

// simulatorOSVersion finds the cached runtime version of a booted simulator.
func simulatorOSVersion(udid string) string {
	return cachedIOSVersion("simulator:"+udid, func() string {
		devices, err := listBootedSimulatorsCached()
		if err != nil {
			return ""
		}
		for _, simulator := range devices {
			if simulator.UDID == udid {
				return iosRuntimeVersion(simulator.Runtime)
			}
		}
		return ""
	})
}

// iosRuntimeVersion converts a simctl runtime identifier such as
// com.apple.CoreSimulator.SimRuntime.iOS-18-3 to "18.3".
func iosRuntimeVersion(runtime string) string {
	index := strings.LastIndex(runtime, "iOS-")
	if index < 0 {
		return ""
	}
	parts := strings.Split(runtime[index+len("iOS-"):], "-")
	for _, part := range parts {
		if part == "" {
			return ""
		}
	}
	return strings.Join(parts, ".")
}

// CheckWDA checks if the iOS automation server is running: the machine socket
// for vphone, the devicekit health endpoint for simulators, WebDriverAgent for
// physical devices.
func (d *IOSDevice) CheckWDA() bool {
	if d.vphone {
		return vphoneCheckAlive(d.udid)
	}
	if d.simulator {
		return devicekitHealthy(d.wdaPort)
	}
	conn, err := d.newConnection(uint16(d.wdaPort))
	if err != nil {
		return false
	}
	conn.Close()
	return true
}

// iosMajorVersion extracts the leading major version from strings such as
// "27.0" or "26.6.2". An unknown version returns 0.
func iosMajorVersion(version string) int {
	version = strings.TrimSpace(version)
	if version == "" {
		return 0
	}
	if idx := strings.IndexByte(version, '.'); idx >= 0 {
		version = version[:idx]
	}
	major, err := strconv.Atoi(version)
	if err != nil || major < 0 {
		return 0
	}
	return major
}

// usesIOSNativeControl reports whether this device should use the iOS 27+
// native control services instead of WebDriverAgent. Only physical devices
// with a known iOS 27+ version qualify; simulators, vphone and unknown
// versions keep their existing paths.
func (d *IOSDevice) usesIOSNativeControl() bool {
	if d.simulator || d.vphone || d.udid == "" {
		return false
	}
	return iosMajorVersion(physicalIOSVersion(d.udid)) >= iosnative.NativeControlMinMajorVersion
}

func (d *IOSDevice) nativeControl() (iosnative.NativeControl, error) {
	if d.nativeCtl != nil {
		return d.nativeCtl, nil
	}
	return iosnative.SharedIOSNativeClient(d.udid), nil
}

func (d *IOSDevice) ensureNativeControl() error {
	ctl, err := d.nativeControl()
	if err != nil {
		return err
	}
	if err := ctl.Ensure(); err != nil {
		return fmt.Errorf("iOS 27+ native control is unavailable for %s: enable Developer Mode and install the Developer Disk Image (the Cryptex1 DDI is fetched and installed automatically when possible), then retry: %w", d.udid, err)
	}
	return nil
}

func (d *IOSDevice) requireNativeControl() (iosnative.NativeControl, error) {
	if err := d.ensureNativeControl(); err != nil {
		return nil, err
	}
	return d.nativeControl()
}

// iosEnsureLocks serializes EnsureWDA per device serial. Every request builds a
// fresh IOSDevice, so the lock is shared across instances keyed by serial
// instead of living on the struct.
var iosEnsureLocks sync.Map // serial -> *sync.Mutex

func (d *IOSDevice) ensureWDALock() *sync.Mutex {
	lock, _ := iosEnsureLocks.LoadOrStore(d.udid, &sync.Mutex{})
	return lock.(*sync.Mutex)
}

type iosWDAStatus struct {
	launched bool
	ready    bool
}

var iosWDAStatuses sync.Map // serial -> *iosWDAStatus

func iosWDAStatusFor(udid string) *iosWDAStatus {
	status, _ := iosWDAStatuses.LoadOrStore(udid, &iosWDAStatus{})
	return status.(*iosWDAStatus)
}

// EnsureWDA ensures that the iOS WebDriverAgent is running on this device.
// If WDA is not running, it will start it and wait up to 15 seconds for it to
// be ready. Concurrent calls for the same device are serialized so the tunnel
// and WDA are only started once.
func (d *IOSDevice) EnsureWDA() error {
	mu := d.ensureWDALock()
	mu.Lock()
	defer mu.Unlock()

	return d.ensureWDA()
}

func (d *IOSDevice) ensureWDA() error {
	if d.usesIOSNativeControl() {
		return d.ensureNativeControl()
	}
	if d.vphone {
		// vphone machines are started and stopped from Launchpad; the socket
		// must already answer before automation calls can go through.
		return CheckVPhoneRunning(d.udid)
	}
	if d.simulator {
		return d.ensureSimulatorRunner()
	}

	if d.wdaClient == nil {
		roundTripper := &wdaRoundTripper{makeRequest: d.makeRequest}
		d.wdaClient = NewWDAClientWithTransport(d.wdaURL(), roundTripper)
	}

	status := iosWDAStatusFor(d.udid)
	if d.CheckWDA() {
		status.launched = true
		status.ready = true
		return nil
	}

	// A successful launch request is enough to make WDA available once the user
	// unlocks the device. Do not launch it again while it is waiting for that
	// confirmation. Only relaunch if WDA had previously been reachable.
	if status.launched {
		if !status.ready {
			return fmt.Errorf("iOS WebDriverAgent launch already requested; unlock the device to finish startup")
		}
		status.launched = false
		status.ready = false
	}

	if err := EnsureIOSUserspaceTunnelForDevice(d.udid); err != nil {
		return errors.Wrap(err, "EnsureWDA")
	}

	slog.Info("iOS WebDriverAgent not running, starting...", "device", d.udid)
	if err := d.launchWDA(); err != nil {
		return errors.Wrap(err, "EnsureWDA")
	}
	status.launched = true

	// Wait for WDA to be ready
	const timeout = 15 * time.Second
	ticker := time.NewTicker(1 * time.Second)
	defer ticker.Stop()
	deadline := time.Now().Add(timeout)

	for time.Now().Before(deadline) {
		if d.CheckWDA() {
			status.ready = true
			slog.Info("iOS WebDriverAgent started successfully", "device", d.udid)
			return nil
		}
		<-ticker.C
	}
	return fmt.Errorf("iOS WebDriverAgent launched but is not reachable; unlock the device and retry")
}

// ensureSimulatorRunner starts the devicekit runner on a booted simulator.
// The runner is installed from a pinned release on first use, so the first
// interaction needs network access.
func (d *IOSDevice) ensureSimulatorRunner() error {
	if d.devicekit == nil {
		d.devicekit = newDevicekitClient(d.wdaPort)
	}
	if confirmed, ok := simulatorRunnerConfirmations.Load(d.udid); ok && confirmed.(int) == d.wdaPort && d.CheckWDA() {
		return nil
	}
	if until, ok := simulatorLaunchFailures.Load(d.udid); ok && time.Now().Before(until.(time.Time)) {
		return fmt.Errorf("devicekit runner for simulator %s failed to start recently; retrying in %s", d.udid, time.Until(until.(time.Time)).Round(time.Second))
	}

	// A runner left behind by an earlier process can hold the port assigned to
	// another simulator. Stop this simulator's runner; if it was healthy, give
	// its listener a moment to close so it can keep the same port. A port that
	// is still occupied afterwards belongs to a foreign process and is skipped
	// before launching, instead of waiting for a two-minute health timeout.
	wasHealthy := d.CheckWDA()
	terminateSimulatorRunner(d.udid)
	if wasHealthy {
		waitSimulatorPortFree(d.wdaPort, 3*time.Second)
	}
	for attempts := 0; simulatorPortOccupied(d.wdaPort); attempts++ {
		if d.wdaConfigured {
			return fmt.Errorf("simulator %s: port %d is already in use; set another WDA port in the device settings", d.udid, d.wdaPort)
		}
		if attempts > 100 {
			return fmt.Errorf("no free port for simulator %s", d.udid)
		}
		d.wdaPort = nextSimulatorPort(d.udid)
		d.mjpegPort = d.wdaPort
		d.devicekit = newDevicekitClient(d.wdaPort)
	}

	slog.Info("starting devicekit runner for iOS simulator", "device", d.udid, "port", d.wdaPort)
	if err := launchSimulatorRunner(d.udid, d.wdaPort); err != nil {
		simulatorLaunchFailures.Store(d.udid, time.Now().Add(simulatorLaunchFailureBackoff))
		return errors.Wrap(err, "EnsureWDA")
	}
	simulatorLaunchFailures.Delete(d.udid)
	simulatorRunnerConfirmations.Store(d.udid, d.wdaPort)
	return nil
}

func (d *IOSDevice) launchWDA() error {
	device, err := getDeviceWithRsdProvider(d.udid)
	if err != nil {
		return errors.Wrap(err, "launchWDA")
	}
	control, err := instruments.NewProcessControl(device)
	if err != nil {
		return errors.Wrap(err, "launchWDA: connect to instruments process control")
	}
	defer control.Close()

	env := map[string]any{
		"USE_PORT":          strconv.Itoa(d.wdaPort),
		"MJPEG_SERVER_PORT": strconv.Itoa(d.mjpegPort),
	}
	pid, err := control.LaunchAppWithArgs(d.wdaBundle, []interface{}{}, env, map[string]any{})
	if err != nil {
		return errors.Wrap(err, "launchWDA")
	}
	slog.Info("iOS WebDriverAgent launch requested", "device", d.udid, "bundle", d.wdaBundle, "pid", pid)
	return nil
}

func (d *IOSDevice) GetScreenSize() (int, int, error) {
	if err := d.EnsureWDA(); err != nil {
		return 0, 0, err
	}
	if d.usesIOSNativeControl() {
		ctl, err := d.requireNativeControl()
		if err != nil {
			return 0, 0, err
		}
		return ctl.GetScreenSize()
	}
	if d.vphone {
		return vphoneScreenSize(d.udid)
	}
	if d.simulator {
		return d.devicekit.ScreenSize()
	}
	return d.wdaClient.GetScreenSize()
}

func (d *IOSDevice) Tap(x, y int) error {
	if err := d.EnsureWDA(); err != nil {
		return err
	}
	if d.usesIOSNativeControl() {
		ctl, err := d.requireNativeControl()
		if err != nil {
			return err
		}
		return ctl.Tap(x, y)
	}
	if d.vphone {
		return vphoneInputError(d.udid, vphoneTap(d.udid, x, y))
	}
	if d.simulator {
		return d.devicekit.Tap(x, y)
	}
	return d.wdaClient.Tap(x, y)
}

func (d *IOSDevice) LongPress(x, y, durationMs int) error {
	if err := d.EnsureWDA(); err != nil {
		return err
	}
	if d.usesIOSNativeControl() {
		ctl, err := d.requireNativeControl()
		if err != nil {
			return err
		}
		return ctl.LongPress(x, y, durationMs)
	}
	if d.vphone {
		return vphoneInputError(d.udid, vphoneLongPress(d.udid, x, y, durationMs))
	}
	if d.simulator {
		return d.devicekit.LongPress(x, y, durationMs)
	}
	return d.wdaClient.LongPress(x, y, durationMs)
}

func (d *IOSDevice) Swipe(x1, y1, x2, y2, durationMs int) error {
	if err := d.EnsureWDA(); err != nil {
		return err
	}
	if d.usesIOSNativeControl() {
		ctl, err := d.requireNativeControl()
		if err != nil {
			return err
		}
		return ctl.Swipe(x1, y1, x2, y2, durationMs)
	}
	if d.vphone {
		return vphoneInputError(d.udid, vphoneSwipe(d.udid, x1, y1, x2, y2, durationMs))
	}
	if d.simulator {
		return d.devicekit.Swipe(x1, y1, x2, y2, durationMs)
	}
	return d.wdaClient.Swipe(x1, y1, x2, y2, durationMs)
}

func (d *IOSDevice) InputText(text string) error {
	if err := d.EnsureWDA(); err != nil {
		return err
	}
	if d.usesIOSNativeControl() {
		ctl, err := d.requireNativeControl()
		if err != nil {
			return err
		}
		return ctl.InputText(text)
	}
	if d.vphone {
		return vphoneInputError(d.udid, vphoneInputText(d.udid, text))
	}
	if d.simulator {
		return d.devicekit.InputText(text)
	}
	return d.wdaClient.InputText(text)
}

func (d *IOSDevice) ClearText() error {
	if err := d.EnsureWDA(); err != nil {
		return err
	}
	if d.usesIOSNativeControl() {
		ctl, err := d.requireNativeControl()
		if err != nil {
			return err
		}
		return ctl.ClearText()
	}
	if d.vphone {
		return vphoneInputError(d.udid, vphoneClearText(d.udid))
	}
	if d.simulator {
		return d.devicekit.ClearText()
	}
	return d.wdaClient.ClearText()
}

// iosHomePressInterval is the minimum gap between two Home presses. Recents
// uses two Home presses separated by this interval to open the app switcher.
// It is a variable so tests can shrink it.
var iosHomePressInterval = 150 * time.Millisecond

// iosHomePressLockTimeout bounds how long a key request waits for another
// Home/recents sequence on the same device, so a stuck device I/O call cannot
// queue requests forever. It is a variable so tests can shrink it.
var iosHomePressLockTimeout = 30 * time.Second

// iosHomePressState serializes Home presses per device serial and remembers
// when the last one completed so adjacent presses stay separated. Every request
// builds a fresh IOSDevice, so the state is shared across instances.
type iosHomePressState struct {
	sem  chan struct{}
	last time.Time
}

var iosHomePressStates sync.Map // serial -> *iosHomePressState

func (d *IOSDevice) homePressState() *iosHomePressState {
	state, _ := iosHomePressStates.LoadOrStore(d.udid, &iosHomePressState{sem: make(chan struct{}, 1)})
	return state.(*iosHomePressState)
}

func (s *iosHomePressState) release() {
	<-s.sem
}

func (d *IOSDevice) lockHomePress() (*iosHomePressState, error) {
	state := d.homePressState()
	timer := time.NewTimer(iosHomePressLockTimeout)
	defer timer.Stop()
	select {
	case state.sem <- struct{}{}:
		return state, nil
	case <-timer.C:
		return nil, fmt.Errorf("timed out after %v waiting for another Home or recents press on %s", iosHomePressLockTimeout, d.udid)
	}
}

// pressHomeLocked waits for the per-device interval after the previous Home
// press, then presses Home. The caller must hold the home press state.
func (d *IOSDevice) pressHomeLocked(state *iosHomePressState) error {
	if !state.last.IsZero() {
		if wait := iosHomePressInterval - time.Since(state.last); wait > 0 {
			time.Sleep(wait)
		}
	}
	if err := d.pressKeyOnce(core.KeyHome, core.MetaNone); err != nil {
		return err
	}
	state.last = time.Now()
	return nil
}

// PressKey presses one key. iOS has no reliable recents key, so recents is
// sent as two Home presses in quick succession to open the app switcher. All
// Home presses share the per-device lock and spacing so concurrent or
// consecutive sequences cannot overlap or trigger an accidental double press.
func (d *IOSDevice) PressKey(keyName core.KeyName, metaState core.MetaState) error {
	switch keyName {
	case core.KeyRecents:
		if metaState != core.MetaNone {
			return fmt.Errorf("hardware button %s does not support modifiers on iOS", keyName)
		}
		state, err := d.lockHomePress()
		if err != nil {
			return err
		}
		defer state.release()
		if err := d.pressHomeLocked(state); err != nil {
			return err
		}
		return d.pressHomeLocked(state)
	case core.KeyHome:
		if metaState != core.MetaNone {
			return d.pressKeyOnce(keyName, metaState)
		}
		state, err := d.lockHomePress()
		if err != nil {
			return err
		}
		defer state.release()
		return d.pressHomeLocked(state)
	default:
		return d.pressKeyOnce(keyName, metaState)
	}
}

func (d *IOSDevice) pressKeyOnce(keyName core.KeyName, metaState core.MetaState) error {
	if err := d.EnsureWDA(); err != nil {
		return err
	}
	if d.usesIOSNativeControl() {
		ctl, err := d.requireNativeControl()
		if err != nil {
			return err
		}
		return ctl.PressKey(iosnative.KeyName(keyName), iosnative.MetaState(metaState))
	}
	if d.vphone {
		return vphoneInputError(d.udid, vphonePressKey(d.udid, keyName, metaState))
	}
	if d.simulator {
		return d.devicekit.PressKey(keyName, metaState)
	}
	return d.wdaClient.PressKey(keyName, metaState)
}

func (d *IOSDevice) Screenshot() (image.Image, error) {
	if d.vphone {
		if err := d.EnsureWDA(); err != nil {
			return nil, err
		}
		return vphoneScreenshot(d.udid, 0)
	}
	if d.simulator {
		if err := d.EnsureWDA(); err != nil {
			return nil, err
		}
		return d.devicekit.Screenshot()
	}
	if d.usesIOSNativeControl() {
		return d.nativeScreenshot()
	}
	slog.Debug("Taking screenshot using Instruments for iOS device", "device", d.udid)
	return d.screenshotWithInstruments()
}

func (d *IOSDevice) nativeScreenshot() (image.Image, error) {
	if err := d.ensureNativeControl(); err != nil {
		return nil, err
	}
	pngBytes, err := iosnative.SharedNativeScreenshotClient(d.udid).CapturePNG()
	if err != nil {
		return nil, errors.Wrap(err, "Screenshot")
	}
	img, _, err := image.Decode(bytes.NewReader(pngBytes))
	if err != nil {
		return nil, errors.Wrap(err, "decode screenshot")
	}
	return img, nil
}

func (d *IOSDevice) screenshotWithInstruments() (image.Image, error) {
	if err := EnsureIOSUserspaceTunnelForDevice(d.udid); err != nil {
		return nil, errors.Wrap(err, "Screenshot")
	}
	device, err := getDeviceWithRsdProvider(d.udid)
	if err != nil {
		return nil, errors.Wrap(err, "Screenshot")
	}
	shots, err := instruments.NewScreenshotService(device)
	if err != nil {
		return nil, errors.Wrap(err, "Screenshot: start instruments screenshot service")
	}
	defer shots.Close()
	data, err := shots.TakeScreenshot()
	if err != nil {
		return nil, errors.Wrap(err, "Screenshot: take screenshot")
	}
	img, _, err := image.Decode(bytes.NewReader(data))
	if err != nil {
		return nil, errors.Wrap(err, "decode screenshot")
	}
	return img, nil
}

func (d *IOSDevice) GetScreens() ([]core.Screen, error) {
	return []core.Screen{{ID: "0"}}, nil
}

// connectMJPEG dials the WDA MJPEG server, retrying briefly because the MJPEG
// listener may come up a moment after the WDA HTTP server that EnsureWDA waits on.
func (d *IOSDevice) connectMJPEG(ctx context.Context) (net.Conn, error) {
	const attempts = 6
	var lastErr error
	for i := 0; i < attempts; i++ {
		if i > 0 {
			select {
			case <-ctx.Done():
				return nil, ctx.Err()
			case <-time.After(500 * time.Millisecond):
			}
		}
		conn, err := d.newConnection(uint16(d.mjpegPort))
		if err == nil {
			return conn, nil
		}
		lastErr = err
	}
	return nil, lastErr
}

// StartWebsocketStream connects to the WebDriverAgent MJPEG server and forwards
// each JPEG frame as a binary websocket message, matching the harmony/demo
// screen frames protocol.
func (d *IOSDevice) StartWebsocketStream(ctx context.Context, conn *websocket.Conn) error {
	if d.vphone {
		if err := d.EnsureWDA(); err != nil {
			return err
		}
		return vphoneScreenStream(ctx, d.udid, conn)
	}
	if err := d.EnsureWDA(); err != nil {
		return err
	}

	streamCtx, streamCancel := context.WithCancel(ctx)
	defer streamCancel()

	if d.simulator {
		return d.devicekit.StreamMJPEG(streamCtx, func(frame []byte) error {
			return conn.WriteMessage(websocket.BinaryMessage, frame)
		})
	}
	if d.usesIOSNativeControl() {
		// The native display stream is HEVC-only and decoded by the browser's
		// WebCodecs. Clients without HEVC support use the pure-Go screenshot
		// stream so no external transcoder is required.
		if core.ScreenStreamCodecFromContext(streamCtx) != core.ScreenStreamCodecHEVC {
			return d.streamNativeScreenshots(streamCtx, conn)
		}
		video, err := iosnative.StartNativeVideoStream(streamCtx, d.udid, core.ScreenStreamBitrateFromContext(streamCtx))
		if err == nil {
			defer video.Close()
			rotationCh, unsubscribe := iosnative.SubscribeOrientation(streamCtx, d.udid, d.nativeInterfaceOrientationDegrees)
			defer unsubscribe()
			return streamNativeHEVC(streamCtx, conn, video, rotationCh)
		}
		slog.Warn("native video stream unavailable, falling back to screenshot stream", "device", d.udid, "error", err)
		return d.streamNativeScreenshots(streamCtx, conn)
	}

	rawConn, err := d.connectMJPEG(streamCtx)
	if err != nil {
		return errors.Wrap(err, "connect to WDA MJPEG server")
	}
	defer rawConn.Close()

	// Close the device connection when the stream context is canceled so the
	// blocking body read below unblocks.
	go func() {
		<-streamCtx.Done()
		rawConn.Close()
	}()

	req, err := http.NewRequestWithContext(streamCtx, http.MethodGet, fmt.Sprintf("http://localhost:%d/", d.mjpegPort), nil)
	if err != nil {
		return errors.Wrap(err, "build MJPEG request")
	}
	req.Header.Set("Accept", "multipart/x-mixed-replace")
	if err := req.Write(rawConn); err != nil {
		return errors.Wrap(err, "write MJPEG request")
	}

	resp, err := http.ReadResponse(bufio.NewReader(rawConn), req)
	if err != nil {
		return errors.Wrap(err, "read MJPEG response")
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("WDA MJPEG server returned HTTP %d", resp.StatusCode)
	}

	return mjpeg.ExtractJPEGFrames(streamCtx, resp.Body, func(frame []byte) error {
		return conn.WriteMessage(websocket.BinaryMessage, frame)
	})
}

func (d *IOSDevice) nativeInterfaceOrientationDegrees(ctx context.Context) (int, error) {
	ctl, err := d.requireNativeControl()
	if err != nil {
		return 0, err
	}
	return ctl.InterfaceOrientation(ctx)
}

// streamNativeHEVC pushes the WebCodecs HEVC config once (after the first SPS
// arrives) followed by raw Annex-B access units as binary messages.
func streamNativeHEVC(ctx context.Context, conn *websocket.Conn, video *iosnative.NativeVideoStream, rotationCh <-chan int) error {
	frames, unsubscribe := video.Subscribe()
	defer unsubscribe()
	sentConfig := false
	sendConfig := func() error {
		if sentConfig {
			return nil
		}
		config, ok := video.HEVCConfigMessage()
		if !ok {
			return nil
		}
		if err := conn.WriteMessage(websocket.TextMessage, config); err != nil {
			return err
		}
		sentConfig = true
		return nil
	}
	// A late viewer joins in the middle of a GOP: skip delta frames until the
	// fresh keyframe requested by Subscribe arrives, so WebCodecs can configure
	// and decode from a clean picture.
	needKeyframe := true
	lastRotation := -1
	ticker := time.NewTicker(time.Second)
	defer ticker.Stop()
	for {
		select {
		case rotation := <-rotationCh:
			if rotation == lastRotation {
				continue
			}
			payload, _ := json.Marshal(map[string]int{"rotation": rotation})
			if err := conn.WriteMessage(websocket.TextMessage, payload); err != nil {
				return err
			}
			lastRotation = rotation
		case <-ticker.C:
			if needKeyframe {
				video.RequestKeyframe()
			}
			if lastRotation < 0 {
				continue
			}
			payload, _ := json.Marshal(map[string]int{"rotation": lastRotation})
			if err := conn.WriteMessage(websocket.TextMessage, payload); err != nil {
				return err
			}
		case frame, ok := <-frames:
			if !ok {
				return nativeVideoStreamEndError(video)
			}
			if needKeyframe {
				if !iosnative.IsHEVCKeyFrame(frame) {
					continue
				}
				needKeyframe = false
			}
			if err := sendConfig(); err != nil {
				return err
			}
			if err := conn.WriteMessage(websocket.BinaryMessage, frame); err != nil {
				return err
			}
		case <-ctx.Done():
			return ctx.Err()
		}
	}
}

func nativeVideoStreamEndError(video *iosnative.NativeVideoStream) error {
	if err := video.Err(); err != nil {
		return err
	}
	return errors.New("native video stream stopped")
}

// streamNativeScreenshots serves JPEG frames for native-control physical
// devices using the persistent Instruments screenshot channel.
func (d *IOSDevice) streamNativeScreenshots(ctx context.Context, conn *websocket.Conn) error {
	if err := d.ensureNativeControl(); err != nil {
		return err
	}
	shots := iosnative.SharedNativeScreenshotClient(d.udid)
	for {
		if err := ctx.Err(); err != nil {
			return err
		}
		pngBytes, err := shots.CapturePNG()
		if err != nil {
			return err
		}
		img, err := png.Decode(bytes.NewReader(pngBytes))
		if err != nil {
			return errors.Wrap(err, "decode native screenshot")
		}
		var buf bytes.Buffer
		if err := jpeg.Encode(&buf, img, &jpeg.Options{Quality: 65}); err != nil {
			return errors.Wrap(err, "encode native screenshot frame")
		}
		if err := conn.WriteMessage(websocket.BinaryMessage, buf.Bytes()); err != nil {
			return err
		}
	}
}

// nativeNodeToDevice converts an iosnative UI tree node into the device
// package's public Node type.
func nativeNodeToDevice(n *iosnative.Node) *core.Node {
	if n == nil {
		return nil
	}
	node := &core.Node{
		ID:      n.ID,
		TagName: n.TagName,
		Rect: core.Rect{
			X:      n.Rect.X,
			Y:      n.Rect.Y,
			Width:  n.Rect.Width,
			Height: n.Rect.Height,
		},
		Props: n.Props,
	}
	if len(n.Children) > 0 {
		node.Children = make([]core.Node, 0, len(n.Children))
		for i := range n.Children {
			child := nativeNodeToDevice(&n.Children[i])
			if child != nil {
				node.Children = append(node.Children, *child)
			}
		}
	}
	return node
}

func (d *IOSDevice) GetUITree() (*core.Node, error) {
	if err := d.EnsureWDA(); err != nil {
		return nil, err
	}
	if d.usesIOSNativeControl() {
		ctl, err := d.requireNativeControl()
		if err != nil {
			return nil, err
		}
		tree, err := ctl.GetUITree()
		if err != nil {
			return nil, err
		}
		return nativeNodeToDevice(tree), nil
	}
	if d.vphone {
		return vphoneUITreeDump(d.udid)
	}
	if d.simulator {
		return d.devicekit.DumpUI()
	}
	req, err := http.NewRequest("GET", d.wdaURL()+"/source?format=json", nil)
	if err != nil {
		return nil, fmt.Errorf("failed to create request: %w", err)
	}
	resp, err := d.makeRequest(req)
	if err != nil {
		return nil, errors.Wrap(err, "getUITree")
	}
	defer resp.Body.Close()

	body, err := io.ReadAll(resp.Body)
	if err != nil {
		return nil, errors.Wrap(err, "getUITree")
	}
	return parseWDASourceToNode(body)
}

func (d *IOSDevice) makeRequest(req *http.Request) (*http.Response, error) {
	port := uint16(80)
	if portStr := req.URL.Port(); portStr != "" {
		if p, err := strconv.ParseUint(portStr, 10, 16); err == nil {
			port = uint16(p)
		}
	}
	conn, err := d.newConnection(port)
	if err != nil {
		return nil, errors.Wrap(err, "makeRequest")
	}
	// Create custom HTTP transport using device connection
	transport := &http.Transport{
		DialContext: func(ctx context.Context, network, addr string) (net.Conn, error) {
			return conn, nil
		},
		DisableKeepAlives: true, // Close conn when resp.Body.Close() is called
	}
	httpClient := http.Client{
		Transport: transport,
	}
	resp, err := httpClient.Do(req)
	if err != nil {
		conn.Close() // Close connection on error since resp.Body.Close() won't be called
		return nil, errors.Wrap(err, "makeRequest")
	}
	return resp, nil
}

func (d *IOSDevice) newConnection(port uint16) (conn net.Conn, err error) {
	if d.simulator {
		// Simulators run on this host, so the runner listens on loopback and
		// there is no usbmuxd hop.
		return net.DialTimeout("tcp", fmt.Sprintf("127.0.0.1:%d", port), 3*time.Second)
	}

	deviceConn, err := ios.NewDeviceConnection(ios.GetUsbmuxdSocket())
	if err != nil {
		return nil, err
	}

	// Close deviceConn on error, but not on success
	defer func() {
		if err != nil {
			deviceConn.Close()
		}
	}()

	usbmux := ios.NewUsbMuxConnection(deviceConn)
	listResult, err := usbmux.ListDevices()
	if err != nil {
		return nil, err
	}

	var deviceEntry *ios.DeviceEntry
	for _, dev := range listResult.DeviceList {
		if dev.Properties.SerialNumber == d.udid {
			deviceEntry = &dev
			break
		}
	}
	if deviceEntry == nil || deviceEntry.DeviceID == 0 {
		return nil, fmt.Errorf("device with udid %s not found", d.udid)
	}
	if err := usbmux.Connect(deviceEntry.DeviceID, port); err != nil {
		return nil, errors.Wrap(err, "usbmux.Connect")
	}
	return deviceConn.Conn(), nil
}

// connectTransport reports which automation protocol the device exposes:
// physical devices use WebDriverAgent, simulators use the devicekit runner.
func (d *IOSDevice) connectTransport() string {
	if d.simulator {
		return "devicekit"
	}
	if d.usesIOSNativeControl() {
		return "native"
	}
	return "wda"
}

func (d *IOSDevice) AcquireDeviceConnect() (*core.DeviceConnectInfo, error) {
	if d.vphone {
		return nil, fmt.Errorf("AcquireDeviceConnect is not supported for vphone devices: no WebDriverAgent or devicekit endpoint")
	}
	if d.usesIOSNativeControl() {
		return nil, fmt.Errorf("AcquireDeviceConnect is not supported for iOS 27+ native control devices: no WebDriverAgent port is running")
	}
	// Hold the same per-device lock as EnsureWDA so the backend port snapshot
	// cannot race with a simulator port reassignment in ensureSimulatorRunner.
	ensureMu := d.ensureWDALock()
	ensureMu.Lock()
	ensureErr := d.ensureWDA()
	backendPort := d.wdaPort
	ensureMu.Unlock()
	if ensureErr != nil {
		return nil, ensureErr
	}
	d.connectMu.Lock()
	defer d.connectMu.Unlock()
	return d.acquireDeviceConnectLocked(backendPort)
}

// acquireDeviceConnectLocked starts a local TCP forwarding listener once per
// device. Caller holds connectMu so a concurrent release cannot close the new
// port.
func (d *IOSDevice) acquireDeviceConnectLocked(backendPort int) (*core.DeviceConnectInfo, error) {
	if d.connectListener != nil {
		// A simulator runner can be restarted on a new port; keep serving the
		// same endpoint but point new connections at the current backend.
		d.connectBackendPort = backendPort
		return d.genDeviceConnectInfoLocked(), nil
	}
	listener, err := net.Listen("tcp", ":0")
	if err != nil {
		return nil, errors.Wrap(err, "failed to listen for iOS connect forwarding")
	}
	d.connectListener = listener
	d.connectClients = make(map[net.Conn]struct{})
	d.connectBackendPort = backendPort
	go d.acceptConnectClients(listener)
	slog.Info("acquired iOS connect bridge", "device", d.udid, "transport", d.connectTransport(), "port", d.connectPortLocked())
	return d.genDeviceConnectInfoLocked(), nil
}

// genDeviceConnectInfoLocked builds the endpoint from the listener. Caller
// holds connectMu.
func (d *IOSDevice) genDeviceConnectInfoLocked() *core.DeviceConnectInfo {
	return &core.DeviceConnectInfo{
		Type:      "tcp",
		Transport: d.connectTransport(),
		Endpoint:  fmt.Sprintf("localhost:%d", d.connectPortLocked()),
	}
}

// connectPortLocked returns the listener port. Caller holds connectMu.
func (d *IOSDevice) connectPortLocked() int {
	if addr, ok := d.connectListener.Addr().(*net.TCPAddr); ok {
		return addr.Port
	}
	_, portStr, err := net.SplitHostPort(d.connectListener.Addr().String())
	if err != nil {
		return 0
	}
	port, _ := strconv.Atoi(portStr)
	return port
}

func (d *IOSDevice) acceptConnectClients(listener net.Listener) {
	for {
		client, err := listener.Accept()
		if err != nil {
			return
		}
		d.connectMu.Lock()
		if d.connectListener != listener || d.connectClients == nil {
			d.connectMu.Unlock()
			client.Close()
			return
		}
		d.connectClients[client] = struct{}{}
		d.connectMu.Unlock()
		go d.forwardConnectClient(client)
	}
}

// forwardConnectClient dials the device automation port over usbmux (physical
// devices) or loopback (devicekit simulators) and proxies both directions so
// HTTP keep-alive and long-lived connections work through the endpoint.
func (d *IOSDevice) forwardConnectClient(client net.Conn) {
	d.connectMu.Lock()
	backendPort := d.connectBackendPort
	d.connectMu.Unlock()
	backend, err := d.newConnection(uint16(backendPort))
	if err != nil {
		slog.Debug("failed to dial iOS device for connect bridge", "device", d.udid, "error", err)
		d.dropConnectConn(client)
		return
	}
	d.connectMu.Lock()
	if d.connectClients == nil {
		d.connectMu.Unlock()
		backend.Close()
		client.Close()
		return
	}
	if _, ok := d.connectClients[client]; !ok {
		d.connectMu.Unlock()
		backend.Close()
		client.Close()
		return
	}
	d.connectClients[backend] = struct{}{}
	d.connectMu.Unlock()

	done := make(chan struct{}, 2)
	copyOne := func(dst, src net.Conn) {
		_, _ = io.Copy(dst, src)
		// Propagate a half-close so the peer can still send its response before
		// both directions finish.
		if cw, ok := dst.(interface{ CloseWrite() error }); ok {
			_ = cw.CloseWrite()
		}
		done <- struct{}{}
	}
	go copyOne(backend, client)
	go copyOne(client, backend)
	<-done
	<-done
	d.dropConnectConn(client)
	d.dropConnectConn(backend)
}

// dropConnectConn closes conn and removes it from the tracked connection set.
func (d *IOSDevice) dropConnectConn(conn net.Conn) {
	d.connectMu.Lock()
	delete(d.connectClients, conn)
	d.connectMu.Unlock()
	conn.Close()
}

func (d *IOSDevice) ReleaseDeviceConnect() (bool, error) {
	d.connectMu.Lock()
	defer d.connectMu.Unlock()
	if d.connectListener == nil {
		return false, nil
	}
	port := d.connectPortLocked()
	listener := d.connectListener
	conns := d.connectClients
	d.connectListener = nil
	d.connectClients = nil
	d.connectBackendPort = 0
	closeErr := listener.Close()
	for conn := range conns {
		conn.Close()
	}
	if closeErr != nil {
		slog.Error("failed to close iOS connect bridge", "device", d.udid, "port", port, "error", closeErr)
		return false, errors.Wrap(closeErr, "failed to close iOS connect bridge")
	}
	slog.Debug("released iOS connect bridge", "device", d.udid, "port", port)
	return true, nil
}

func (d *IOSDevice) Connect(socketAddr string) (net.Conn, error) {
	// Parse socketAddr to extract port number
	// Support formats: "port", "localhost:port", or "host:port"
	if socketAddr == "wda" {
		if d.usesIOSNativeControl() {
			return nil, fmt.Errorf("iOS 27+ native control devices have no WebDriverAgent endpoint; use native control APIs instead")
		}
		if err := d.EnsureWDA(); err != nil {
			return nil, err
		}
		socketAddr = strconv.Itoa(d.wdaPort)
	}
	var portStr string
	if strings.Contains(socketAddr, ":") {
		_, portStr, _ = net.SplitHostPort(socketAddr)
	} else {
		portStr = socketAddr
	}

	port, err := strconv.ParseUint(portStr, 10, 16)
	if err != nil {
		return nil, fmt.Errorf("invalid port number '%s': %w", portStr, err)
	}

	// Use the existing newConnection method to connect via usbmux
	return d.newConnection(uint16(port))
}
