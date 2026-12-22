package iosnative

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"log/slog"
	"net/url"
	"strings"
	"sync"
	"time"

	"github.com/danielpaulus/go-ios/ios"
	"github.com/danielpaulus/go-ios/ios/coredevice"
	"github.com/danielpaulus/go-ios/ios/instruments"
	"github.com/danielpaulus/go-ios/ios/xpc"
	"github.com/google/uuid"
	"howett.net/plist"

	"github.com/uiautodev/uiautodev/webserver/device/internal/core"
)

const (
	nativeAppServiceName      = "com.apple.coredevice.appservice"
	nativeDisplayServiceName  = "com.apple.coredevice.deviceinfo"
	nativeLocationServiceName = "com.apple.coredevice.locationservice"
	nativePasteboardService   = "com.apple.coredevice.pasteboardservice"
	nativeUniversalHIDName    = "com.apple.coredevice.hid.universalhidservice"
	nativeIndigoHIDName       = "com.apple.coredevice.hid.indigo"

	nativeFeatureLaunchApp      = "com.apple.coredevice.feature.launchapplication"
	nativeFeatureListProcesses  = "com.apple.coredevice.feature.listprocesses"
	nativeFeatureListApps       = "com.apple.coredevice.feature.listapps"
	nativeFeatureStreamAppList  = "com.apple.coredevice.feature.streamapplist"
	nativeFeatureSendSignal     = "com.apple.coredevice.feature.sendsignaltoprocess"
	nativeFeatureGetDisplayInfo = "com.apple.coredevice.feature.getdisplayinfo"
)

// NativeControl is the per-device control surface used for physical iOS 27+
// devices. The real implementation lives in iosNativeClient; tests replace it
// per IOSDevice.
type NativeControl interface {
	Ensure() error
	Close() error
	GetScreenSize() (int, int, error)
	GetUITree() (*Node, error)
	Tap(x, y int) error
	Swipe(x1, y1, x2, y2, durationMs int) error
	Touch(phase nativeTouchAction, x, y float64) error
	InputText(text string) error
	ClearText() error
	PressKey(keyName KeyName, metaState MetaState) error
	StartApp(appID string) (CurrentApp, error)
	StopApp(appID string) error
	CurrentApp() (CurrentApp, error)
	SetLocation(location DeviceLocation) error
	ClearLocation() error
	InterfaceOrientation(ctx context.Context) (int, error)
}

var (
	nativeEnsureTunnel    = func(udid string) error { return EnsureTunnel(udid) }
	nativeGetDevice       = func(udid string) (ios.DeviceEntry, error) { return GetDeviceWithRsd(udid) }
	nativeAXSnapshotFunc  = nativeAXSnapshot
	nativeDisplaySizeFunc = func(n *iosNativeClient) (int, int, error) { return n.displayScreenSize() }
	nativeEnsureDDI       = EnsureDDI
	nativeAppListTimeout  = 30 * time.Second

	nativeClientsMu sync.Mutex
	nativeClients   = map[string]*iosNativeClient{}
)

// SharedIOSNativeClient returns the process-wide native client for a UDID.
func SharedIOSNativeClient(udid string) *iosNativeClient {
	nativeClientsMu.Lock()
	defer nativeClientsMu.Unlock()
	if client, ok := nativeClients[udid]; ok {
		return client
	}
	client := &iosNativeClient{udid: udid}
	nativeClients[udid] = client
	return client
}

// iosNativeClient drives a physical iOS 27+ device through the CoreDevice and
// remoteAXService endpoints exposed over the userspace RSD tunnel.
type iosNativeClient struct {
	udid string

	// lifecycleMu serializes device/child-connection creation and reset. Lock
	// order is lifecycleMu -> child mutex -> n.mu.
	lifecycleMu sync.Mutex
	mu          sync.Mutex
	device      ios.DeviceEntry
	hasDevice   bool

	hidMu       sync.Mutex
	hid         *nativeHIDClient
	coreMu      sync.Mutex
	appConn     *nativeCoreDeviceConn
	displayMu   sync.Mutex
	displayConn *nativeCoreDeviceConn
	locMu       sync.Mutex
	location    nativeLocationService
	// locationPendingClear stays set after a failed clear so the next request
	// retries instead of treating a missing cached service as cleared.
	locationPendingClear bool
	pbMu                 sync.Mutex
	pb                   *nativePasteboardClient
	axMu                 sync.Mutex

	touchMu   sync.Mutex
	touchDown bool
	touchX    float64
	touchY    float64
}

func (n *iosNativeClient) ensureDevice() error {
	n.lifecycleMu.Lock()
	defer n.lifecycleMu.Unlock()
	n.mu.Lock()
	defer n.mu.Unlock()
	_, err := n.ensureDeviceLocked()
	return err
}

func (n *iosNativeClient) Ensure() error {
	if err := n.ensureDevice(); err == nil {
		return nil
	}
	_ = n.resetState()
	return n.ensureDevice()
}

func (n *iosNativeClient) resetSession() {
	n.lifecycleMu.Lock()
	defer n.lifecycleMu.Unlock()
	_ = n.resetStateLocked()
}

func (n *iosNativeClient) invalidateDevice() { n.resetSession() }

func (n *iosNativeClient) invalidateDeviceLocked() {
	n.mu.Lock()
	n.hasDevice = false
	n.device = ios.DeviceEntry{}
	n.mu.Unlock()
}

func (n *iosNativeClient) ensureDeviceLocked() (*ios.DeviceEntry, error) {
	if n.hasDevice {
		return &n.device, nil
	}
	if err := nativeEnsureTunnel(n.udid); err != nil {
		return nil, err
	}
	device, err := nativeGetDevice(n.udid)
	if err != nil {
		return nil, err
	}
	if !device.SupportsRsd() {
		return nil, fmt.Errorf("device %s does not expose RSD developer services", n.udid)
	}
	missing := MissingNativeServices(device)
	if len(missing) > 0 {
		// The missing services come from the Developer Disk Image. On iOS 27+
		// the device receives it as a cryptex through cryptexd, which is
		// still advertised — install it once and look the handshake up again.
		// When the install is impossible (no cryptexd, offline, Developer
		// Mode off) the error carries the reason; WDA is never a fallback
		// for iOS 27+ native control.
		if err := nativeEnsureDDI(n.udid); err != nil {
			return nil, fmt.Errorf("device %s does not advertise %s: %w (%s)", n.udid, missing[0], err, ddiInstallHint(missing))
		}
		device, err = nativeGetDevice(n.udid)
		if err != nil {
			return nil, err
		}
		if missing := MissingNativeServices(device); len(missing) > 0 {
			return nil, fmt.Errorf("device %s does not advertise %s after the DDI install (%s)", n.udid, missing[0], ddiInstallHint(missing))
		}
	}
	n.device = device
	n.hasDevice = true
	return &n.device, nil
}

func (n *iosNativeClient) deviceEntry() (ios.DeviceEntry, error) {
	n.mu.Lock()
	defer n.mu.Unlock()
	device, err := n.ensureDeviceLocked()
	if err != nil {
		return ios.DeviceEntry{}, err
	}
	return *device, nil
}

func (n *iosNativeClient) Close() error {
	return errors.Join(n.resetState()...)
}

// resetState drops the device entry first, then closes cached connections
// under lifecycleMu so no child getter can build a connection from the old
// device while reset is in progress.
func (n *iosNativeClient) resetState() []error {
	n.lifecycleMu.Lock()
	defer n.lifecycleMu.Unlock()
	return n.resetStateLocked()
}

// resetStateLocked is resetState with lifecycleMu already held.
func (n *iosNativeClient) resetStateLocked() []error {
	var errs []error
	n.invalidateDeviceLocked()
	n.hidMu.Lock()
	if n.hid != nil {
		if err := n.hid.Close(); err != nil {
			errs = append(errs, err)
		}
		n.hid = nil
	}
	n.hidMu.Unlock()
	n.coreMu.Lock()
	if n.appConn != nil {
		if err := n.appConn.Close(); err != nil {
			errs = append(errs, err)
		}
		n.appConn = nil
	}
	n.coreMu.Unlock()
	n.displayMu.Lock()
	if n.displayConn != nil {
		if err := n.displayConn.Close(); err != nil {
			errs = append(errs, err)
		}
		n.displayConn = nil
	}
	n.displayMu.Unlock()
	n.locMu.Lock()
	if n.location != nil {
		svc := n.location
		n.location = nil
		if err := svc.StopSimulateLocation(); err != nil {
			errs = append(errs, err)
			n.locationPendingClear = true
			svc.Close()
		} else {
			n.locationPendingClear = false
		}
	}
	n.locMu.Unlock()
	n.pbMu.Lock()
	if n.pb != nil {
		if err := n.pb.Close(); err != nil {
			errs = append(errs, err)
		}
		n.pb = nil
	}
	n.pbMu.Unlock()
	closeNativeAXSession(n.udid)
	return errs
}

func (n *iosNativeClient) hidClient() (*nativeHIDClient, error) {
	n.lifecycleMu.Lock()
	defer n.lifecycleMu.Unlock()
	n.hidMu.Lock()
	defer n.hidMu.Unlock()
	if n.hid != nil {
		return n.hid, nil
	}
	device, err := n.deviceEntry()
	if err != nil {
		return nil, err
	}
	hid, err := newNativeHIDClient(device, n.invalidateDevice)
	if err != nil {
		n.invalidateDeviceLocked()
		return nil, err
	}
	n.hid = hid
	return hid, nil
}

func (n *iosNativeClient) appService() (*nativeCoreDeviceConn, error) {
	n.lifecycleMu.Lock()
	defer n.lifecycleMu.Unlock()
	n.coreMu.Lock()
	defer n.coreMu.Unlock()
	if n.appConn != nil {
		return n.appConn, nil
	}
	device, err := n.deviceEntry()
	if err != nil {
		return nil, err
	}
	conn, err := newNativeCoreDeviceConn(device, nativeAppServiceName)
	if err != nil {
		n.invalidateDeviceLocked()
		return nil, err
	}
	conn.onInvalidate = func() { n.dropAppConn(conn) }
	conn.onReconnect = func() { n.attachAppConn(conn) }
	n.appConn = conn
	return conn, nil
}

func (n *iosNativeClient) dropAppConn(conn *nativeCoreDeviceConn) {
	n.coreMu.Lock()
	if n.appConn == conn {
		n.appConn = nil
	}
	n.coreMu.Unlock()
}

func (n *iosNativeClient) attachAppConn(conn *nativeCoreDeviceConn) {
	n.coreMu.Lock()
	if n.appConn == nil {
		n.appConn = conn
	}
	n.coreMu.Unlock()
}

func (n *iosNativeClient) displayService() (*nativeCoreDeviceConn, error) {
	n.lifecycleMu.Lock()
	defer n.lifecycleMu.Unlock()
	n.displayMu.Lock()
	defer n.displayMu.Unlock()
	if n.displayConn != nil {
		return n.displayConn, nil
	}
	device, err := n.deviceEntry()
	if err != nil {
		return nil, err
	}
	conn, err := newNativeCoreDeviceConn(device, nativeDisplayServiceName)
	if err != nil {
		n.invalidateDeviceLocked()
		return nil, err
	}
	n.displayConn = conn
	return conn, nil
}

func (n *iosNativeClient) GetScreenSize() (int, int, error) {
	if w, h, err := nativeDisplaySizeFunc(n); err == nil {
		return w, h, nil
	}
	// Fall back to the accessibility tree if the device info service is
	// unavailable; both sources are read fresh so rotation is reflected.
	root, err := n.GetUITree()
	if err != nil {
		return 0, 0, err
	}
	w, h := nativeNodeScreenBounds(root)
	if w <= 0 || h <= 0 {
		return 0, 0, errors.New("native accessibility tree has no screen bounds")
	}
	return w, h, nil
}

func (n *iosNativeClient) displayScreenSize() (int, int, error) {
	conn, err := n.displayService()
	if err != nil {
		return 0, 0, err
	}
	resp, err := conn.call(nativeFeatureGetDisplayInfo, map[string]interface{}{})
	if err != nil {
		n.resetSession()
		return 0, 0, err
	}
	return parseNativeDisplaySize(resp)
}

func nativePrimaryDisplay(resp map[string]interface{}) (map[string]interface{}, float64, float64, error) {
	output, ok := resp["CoreDevice.output"].(map[string]interface{})
	if !ok {
		output = resp
	}
	rawDisplays, ok := output["displays"].([]interface{})
	if !ok || len(rawDisplays) == 0 {
		return nil, 0, 0, errors.New("getdisplayinfo response has no displays")
	}
	var bestDisplay map[string]interface{}
	var bestW, bestH float64
	bestScore := -1
	for _, raw := range rawDisplays {
		display, ok := raw.(map[string]interface{})
		if !ok {
			continue
		}
		if external, ok := axBool(display["external"]); ok && external {
			continue
		}
		w, h, ok := displayDimensions(display)
		if !ok || w <= 0 || h <= 0 {
			continue
		}
		score := 0
		if primary, _ := axBool(display["primary"]); primary {
			score += 8
		}
		active, hasActive := axBool(display["active"])
		if !hasActive {
			active, _ = axBool(display["current"])
		}
		if !active {
			if state, ok := display["backlightState"].(string); ok && state == "activeOn" {
				active = true
			}
		}
		if active {
			score += 4
		}
		if score > bestScore {
			bestScore, bestDisplay, bestW, bestH = score, display, w, h
		}
	}
	if bestScore < 0 {
		return nil, 0, 0, errors.New("getdisplayinfo response has no usable display size")
	}
	return bestDisplay, bestW, bestH, nil
}

// parseNativeDisplaySize converts the active primary display's pixel bounds to
// logical points using its pointScale.
func parseNativeDisplaySize(resp map[string]interface{}) (int, int, error) {
	display, w, h, err := nativePrimaryDisplay(resp)
	if err != nil {
		return 0, 0, err
	}
	if scale, ok := axFloat(display["pointScale"]); ok && scale > 1 {
		w /= scale
		h /= scale
	}
	return int(w + 0.5), int(h + 0.5), nil
}

func parseNativeDisplayPixelSize(resp map[string]interface{}) (int, int, error) {
	_, w, h, err := nativePrimaryDisplay(resp)
	if err != nil {
		return 0, 0, err
	}
	return int(w + 0.5), int(h + 0.5), nil
}

func displayDimensions(display map[string]interface{}) (float64, float64, bool) {
	if bounds, ok := display["bounds"].([]interface{}); ok && len(bounds) >= 2 {
		if corner, ok := bounds[1].([]interface{}); ok && len(corner) >= 2 {
			w, ok1 := axFloat(corner[0])
			h, ok2 := axFloat(corner[1])
			if ok1 && ok2 {
				return w, h, true
			}
		}
	}
	for _, key := range []string{"size", "nativeSize"} {
		if pair, ok := display[key].([]interface{}); ok && len(pair) >= 2 {
			w, ok1 := axFloat(pair[0])
			h, ok2 := axFloat(pair[1])
			if ok1 && ok2 {
				return w, h, true
			}
		}
		if size, ok := display[key].(map[string]interface{}); ok {
			w, ok1 := axFloat(size["width"])
			h, ok2 := axFloat(size["height"])
			if ok1 && ok2 {
				return w, h, true
			}
		}
	}
	if mode, ok := display["currentMode"].(map[string]interface{}); ok {
		if w, h, ok := displayDimensions(map[string]interface{}{"size": mode["size"]}); ok {
			return w, h, true
		}
	}
	return 0, 0, false
}

func nativeNodeScreenBounds(root *Node) (int, int) {
	if root == nil {
		return 0, 0
	}
	if root.Rect.Width > 0 && root.Rect.Height > 0 {
		return root.Rect.Width, root.Rect.Height
	}
	maxW, maxH := 0, 0
	var walk func(node *Node)
	walk = func(node *Node) {
		if node == nil {
			return
		}
		if right := node.Rect.X + node.Rect.Width; right > maxW {
			maxW = right
		}
		if bottom := node.Rect.Y + node.Rect.Height; bottom > maxH {
			maxH = bottom
		}
		for i := range node.Children {
			walk(&node.Children[i])
		}
	}
	walk(root)
	return maxW, maxH
}

func (n *iosNativeClient) GetUITree() (*Node, error) {
	n.axMu.Lock()
	defer n.axMu.Unlock()
	root, _, err := n.axSnapshot()
	return root, err
}

func (n *iosNativeClient) axSnapshotOnce() (*Node, int64, error) {
	device, err := n.deviceEntry()
	if err != nil {
		return nil, 0, err
	}
	return nativeAXSnapshotFunc(context.Background(), device)
}

func (n *iosNativeClient) axSnapshot() (*Node, int64, error) {
	root, pid, err := n.axSnapshotOnce()
	if err == nil {
		return root, pid, nil
	}
	_ = n.resetState()
	return n.axSnapshotOnce()
}

func (n *iosNativeClient) Tap(x, y int) error {
	w, h, err := n.GetScreenSize()
	if err != nil {
		return err
	}
	hid, err := n.hidClient()
	if err != nil {
		return err
	}
	return hid.Tap(x, y, w, h)
}

func (n *iosNativeClient) Swipe(x1, y1, x2, y2, durationMs int) error {
	w, h, err := n.GetScreenSize()
	if err != nil {
		return err
	}
	hid, err := n.hidClient()
	if err != nil {
		return err
	}
	return hid.Swipe(x1, y1, x2, y2, durationMs, w, h)
}

func (n *iosNativeClient) PressKey(keyName KeyName, metaState MetaState) error {
	hid, err := n.hidClient()
	if err != nil {
		return err
	}
	return hid.PressKey(keyName, metaState)
}

func (n *iosNativeClient) StartApp(appID string) (CurrentApp, error) {
	conn, err := n.appService()
	if err != nil {
		return CurrentApp{}, err
	}
	if _, err := conn.call(nativeFeatureLaunchApp, buildCoreDeviceLaunchInput(appID)); err != nil {
		n.resetSession()
		return CurrentApp{}, err
	}
	return CurrentApp{AppID: appID}, nil
}

func (n *iosNativeClient) StopApp(appID string) error {
	conn, err := n.appService()
	if err != nil {
		return err
	}
	processes, err := conn.resolvedProcesses()
	if err != nil {
		n.resetSession()
		return err
	}
	stopped := false
	for _, proc := range processes {
		if proc.BundleID != appID {
			continue
		}
		if _, err := conn.call(nativeFeatureSendSignal, buildCoreDeviceSignalInput(proc.PID)); err != nil {
			n.resetSession()
			return err
		}
		stopped = true
	}
	if !stopped {
		return fmt.Errorf("app %s is not running or its process could not be identified", appID)
	}
	return nil
}

func (n *iosNativeClient) CurrentApp() (CurrentApp, error) {
	device, err := n.deviceEntry()
	if err != nil {
		return CurrentApp{}, err
	}
	pid, err := nativeAXFrontmostPID(context.Background(), device)
	if err != nil {
		_ = n.resetState()
		if device, err = n.deviceEntry(); err != nil {
			return CurrentApp{}, err
		}
		pid, err = nativeAXFrontmostPID(context.Background(), device)
	}
	if err != nil {
		return CurrentApp{}, err
	}
	if pid <= 0 {
		return CurrentApp{}, errors.New("accessibility tree did not report a foreground app pid")
	}
	conn, err := n.appService()
	if err != nil {
		return CurrentApp{}, err
	}
	processes, err := conn.resolvedProcesses()
	if err != nil {
		n.resetSession()
		return CurrentApp{}, err
	}
	for _, proc := range processes {
		if proc.PID == int(pid) && proc.BundleID != "" {
			return CurrentApp{AppID: proc.BundleID}, nil
		}
	}
	return CurrentApp{}, fmt.Errorf("CoreDevice did not resolve foreground pid %d to a bundle id", pid)
}

func buildCoreDeviceLaunchInput(bundleID string) map[string]interface{} {
	platformOptions, _ := plist.Marshal(map[string]interface{}{}, plist.BinaryFormat)
	return map[string]interface{}{
		"applicationSpecifier": map[string]interface{}{
			"bundleIdentifier": map[string]interface{}{
				"_0": bundleID,
			},
		},
		"options": map[string]interface{}{
			"arguments":                     []interface{}{},
			"environmentVariables":          map[string]interface{}{},
			"platformSpecificOptions":       platformOptions,
			"standardIOUsesPseudoterminals": true,
			"startStopped":                  false,
			"terminateExisting":             false,
			"user": map[string]interface{}{
				"active": true,
			},
			"workingDirectory": nil,
		},
		"standardIOIdentifiers": map[string]interface{}{},
	}
}

func buildCoreDeviceSignalInput(pid int) map[string]interface{} {
	return map[string]interface{}{
		"process": map[string]interface{}{
			"processIdentifier": int64(pid),
		},
		"signal": int64(9),
	}
}

func buildCoreDeviceListProcessesRequest(deviceID string) map[string]interface{} {
	return coredevice.BuildRequest(deviceID, nativeFeatureListProcesses, nil)
}

type nativeXPCConnection interface {
	Send(data map[string]interface{}, flags ...uint32) error
	ReceiveOnServerClientStream() (map[string]interface{}, error)
	ReceiveOnClientServerStream() (map[string]interface{}, error)
	Close() error
}

type nativeCoreDeviceConn struct {
	connMu   sync.RWMutex
	conn     nativeXPCConnection
	deviceID string
	callMu   sync.Mutex

	open         func() (nativeXPCConnection, error)
	onInvalidate func()
	onReconnect  func()

	invalidateMu sync.Mutex
	invalidated  bool
}

func newNativeCoreDeviceConn(device ios.DeviceEntry, service string) (*nativeCoreDeviceConn, error) {
	if device.Rsd == nil || device.Rsd.GetPort(service) <= 0 {
		return nil, fmt.Errorf("device does not advertise %s", service)
	}
	conn, err := ios.ConnectToXpcServiceTunnelIface(device, service)
	if err != nil {
		return nil, fmt.Errorf("connect %s: %w", service, err)
	}
	return &nativeCoreDeviceConn{
		conn:     conn,
		deviceID: newNativeUUID(),
		open: func() (nativeXPCConnection, error) {
			if device.Rsd == nil || device.Rsd.GetPort(service) <= 0 {
				return nil, fmt.Errorf("device does not advertise %s", service)
			}
			return ios.ConnectToXpcServiceTunnelIface(device, service)
		},
	}, nil
}

func (c *nativeCoreDeviceConn) currentConn() nativeXPCConnection {
	c.connMu.RLock()
	defer c.connMu.RUnlock()
	return c.conn
}

func (c *nativeCoreDeviceConn) setConn(conn nativeXPCConnection) {
	c.connMu.Lock()
	c.conn = conn
	c.connMu.Unlock()
}

func (c *nativeCoreDeviceConn) takeConn() nativeXPCConnection {
	c.connMu.Lock()
	defer c.connMu.Unlock()
	conn := c.conn
	c.conn = nil
	return conn
}

func (c *nativeCoreDeviceConn) Close() error {
	conn := c.takeConn()
	if conn == nil {
		return nil
	}
	return conn.Close()
}

func (c *nativeCoreDeviceConn) isInvalidated() bool {
	c.invalidateMu.Lock()
	defer c.invalidateMu.Unlock()
	return c.invalidated
}

func (c *nativeCoreDeviceConn) invalidate() {
	// Keep invalidateMu until the old connection is drained so a concurrent
	// reconnect cannot adopt it or replace a freshly opened connection.
	c.invalidateMu.Lock()
	defer c.invalidateMu.Unlock()
	if c.invalidated {
		return
	}
	c.invalidated = true
	if c.onInvalidate != nil {
		c.onInvalidate()
	}
	if conn := c.takeConn(); conn != nil {
		_ = conn.Close()
	}
}

func (c *nativeCoreDeviceConn) call(feature string, input map[string]interface{}) (map[string]interface{}, error) {
	return c.callWithContext(context.Background(), feature, input)
}

func (c *nativeCoreDeviceConn) callWithContext(ctx context.Context, feature string, input map[string]interface{}) (map[string]interface{}, error) {
	// xpc.Connection has no internal write lock. CoreDevice replies carry no
	// request id, so Send+Receive must be one atomic exchange per connection.
	c.callMu.Lock()
	defer c.callMu.Unlock()
	return c.callLocked(ctx, feature, input)
}

func (c *nativeCoreDeviceConn) callLocked(ctx context.Context, feature string, input map[string]interface{}) (map[string]interface{}, error) {
	stop := context.AfterFunc(ctx, c.invalidate)
	defer stop()
	conn := c.currentConn()
	if conn == nil {
		return nil, fmt.Errorf("CoreDevice %s failed: connection closed", feature)
	}
	req := coredevice.BuildRequest(c.deviceID, feature, input)
	if err := conn.Send(req, xpc.HeartbeatRequestFlag); err != nil {
		if ctxErr := ctx.Err(); ctxErr != nil {
			return nil, fmt.Errorf("send %s: %w", feature, ctxErr)
		}
		return nil, fmt.Errorf("send %s: %w", feature, err)
	}
	resp, err := conn.ReceiveOnServerClientStream()
	if err != nil {
		if ctxErr := ctx.Err(); ctxErr != nil {
			return nil, fmt.Errorf("receive %s: %w", feature, ctxErr)
		}
		return nil, fmt.Errorf("receive %s: %w", feature, err)
	}
	if ctxErr := ctx.Err(); ctxErr != nil {
		return nil, fmt.Errorf("receive %s: %w", feature, ctxErr)
	}
	if e, ok := resp["CoreDevice.error"]; ok {
		return nil, fmt.Errorf("CoreDevice %s failed: %v", feature, e)
	}
	return resp, nil
}

type nativeProcess struct {
	PID              int
	BundleID         string
	BundleIDInferred bool
	Path             string
}

func (c *nativeCoreDeviceConn) listProcesses() ([]nativeProcess, error) {
	resp, err := c.call(nativeFeatureListProcesses, map[string]interface{}{})
	if err != nil {
		return nil, err
	}
	return parseNativeProcesses(resp)
}

type nativeApp struct {
	BundleID string
	Path     string
}

// buildNativeListAppsInput builds the InstalledAppsRequestParams dictionary.
// Every key is required; missing ones fail decoding with
// NSCoderValueNotFoundError on iOS 26+.
func buildNativeListAppsInput() map[string]interface{} {
	return map[string]interface{}{
		"includeAppClips":            false,
		"includeRemovableApps":       true,
		"includeHiddenApps":          true,
		"includeInternalApps":        true,
		"includeDefaultApps":         true,
		"requireContainerAccess":     false,
		"includeAppGroupIdentifiers": false,
		"includeContainerPaths":      false,
	}
}

// buildNativeStreamAppsRequest wraps the app filters in the side-channel
// container iOS 27's streamapplist feature expects.
func buildNativeStreamAppsRequest(deviceID string, sideChannel uuid.UUID) map[string]interface{} {
	return map[string]interface{}{
		"CoreDevice.CoreDeviceDDIProtocolVersion": int64(2),
		"CoreDevice.action":                       map[string]interface{}{},
		"CoreDevice.coreDeviceVersion": map[string]interface{}{
			"components":              []interface{}{uint64(629), uint64(3)},
			"originalComponentsCount": int64(2),
			"stringValue":             "629.3",
		},
		"CoreDevice.deviceIdentifier":  deviceID,
		"CoreDevice.featureIdentifier": nativeFeatureStreamAppList,
		"CoreDevice.input": map[string]interface{}{
			"actualInput": buildNativeListAppsInput(),
			"streamProxy": map[string]interface{}{"sideChannel": sideChannel},
		},
		"CoreDevice.invocationIdentifier": newNativeUUID(),
	}
}

func parseNativeStreamStatus(resp map[string]interface{}, sideChannel string) (bool, []interface{}, error) {
	msgSideChannel := ""
	switch id := resp["XPCSideChannel.uniqueIdentifier"].(type) {
	case string:
		msgSideChannel = id
	case uuid.UUID:
		msgSideChannel = id.String()
	}
	if msgSideChannel != "" && !strings.EqualFold(msgSideChannel, sideChannel) {
		return false, nil, nil
	}
	if len(resp) == 0 {
		return false, nil, nil
	}
	if e, ok := resp["CoreDevice.error"]; ok {
		return false, nil, fmt.Errorf("CoreDevice %s failed: %v", nativeFeatureStreamAppList, e)
	}
	status, ok := resp["CoreDevice.XPCMessageKey.sideChannelStatus"].(map[string]interface{})
	if !ok {
		return false, nil, fmt.Errorf("CoreDevice %s stream response has no sideChannelStatus", nativeFeatureStreamAppList)
	}
	if e, ok := status["receivedError"]; ok {
		return false, nil, fmt.Errorf("CoreDevice %s stream receivedError: %v", nativeFeatureStreamAppList, e)
	}
	if _, ok := status["finishStreaming"]; ok {
		return true, nil, nil
	}
	pushing, ok := status["pushing"].(map[string]interface{})
	if !ok {
		return false, nil, fmt.Errorf("CoreDevice %s stream status has neither pushing nor finishStreaming", nativeFeatureStreamAppList)
	}
	elements, ok := pushing["elements"].([]interface{})
	if !ok {
		return false, nil, fmt.Errorf("CoreDevice %s stream pushing has no elements", nativeFeatureStreamAppList)
	}
	return false, elements, nil
}

func (c *nativeCoreDeviceConn) streamListApps(ctx context.Context) ([]nativeApp, error) {
	sideChannel := uuid.New()
	req := buildNativeStreamAppsRequest(c.deviceID, sideChannel)
	c.callMu.Lock()
	defer c.callMu.Unlock()
	stop := context.AfterFunc(ctx, c.invalidate)
	defer stop()
	conn := c.currentConn()
	if conn == nil {
		return nil, fmt.Errorf("CoreDevice %s failed: connection closed", nativeFeatureStreamAppList)
	}
	if err := conn.Send(req, xpc.HeartbeatRequestFlag); err != nil {
		if ctxErr := ctx.Err(); ctxErr != nil {
			return nil, fmt.Errorf("send %s: %w", nativeFeatureStreamAppList, ctxErr)
		}
		return nil, fmt.Errorf("send %s: %w", nativeFeatureStreamAppList, err)
	}
	var raw []interface{}
	for {
		resp, err := conn.ReceiveOnClientServerStream()
		if err != nil {
			if ctxErr := ctx.Err(); ctxErr != nil {
				return nil, fmt.Errorf("receive %s: %w", nativeFeatureStreamAppList, ctxErr)
			}
			return nil, fmt.Errorf("receive %s: %w", nativeFeatureStreamAppList, err)
		}
		if ctxErr := ctx.Err(); ctxErr != nil {
			return nil, fmt.Errorf("receive %s: %w", nativeFeatureStreamAppList, ctxErr)
		}
		done, elements, err := parseNativeStreamStatus(resp, sideChannel.String())
		if err != nil {
			return nil, err
		}
		raw = append(raw, elements...)
		if done {
			return parseNativeAppEntries(raw), nil
		}
	}
}

// reconnectIfInvalidated rebuilds the XPC connection only after invalidate
// closed it. The replacement is opened before any old handle is released.
func (c *nativeCoreDeviceConn) reconnectIfInvalidated() error {
	if !c.isInvalidated() {
		return nil
	}
	c.callMu.Lock()
	defer c.callMu.Unlock()
	if !c.isInvalidated() {
		return nil
	}
	if c.open == nil {
		return errors.New("CoreDevice connection cannot be recreated")
	}
	conn, err := c.open()
	if err != nil {
		return fmt.Errorf("reconnect CoreDevice service: %w", err)
	}
	c.invalidateMu.Lock()
	old := c.currentConn()
	c.setConn(conn)
	c.invalidated = false
	cb := c.onReconnect
	c.invalidateMu.Unlock()
	if old != nil {
		_ = old.Close()
	}
	if cb != nil {
		cb()
	}
	return nil
}

func (c *nativeCoreDeviceConn) listApps() ([]nativeApp, error) {
	ctx, cancel := context.WithTimeout(context.Background(), nativeAppListTimeout)
	apps, err := c.streamListApps(ctx)
	cancel()
	if err == nil {
		return apps, nil
	}
	c.invalidate()
	slog.Debug("native streamapplist failed; falling back to listapps", "error", err)
	if rerr := c.reconnectIfInvalidated(); rerr != nil {
		return nil, fmt.Errorf("streamapplist failed (%v); reconnect for listapps fallback: %w", err, rerr)
	}
	apps, legacyErr := c.listAppsLegacy()
	if legacyErr != nil {
		return nil, fmt.Errorf("streamapplist failed (%v); listapps fallback: %w", err, legacyErr)
	}
	return apps, nil
}

func (c *nativeCoreDeviceConn) listAppsLegacy() ([]nativeApp, error) {
	ctx, cancel := context.WithTimeout(context.Background(), nativeAppListTimeout)
	defer cancel()
	resp, err := c.callWithContext(ctx, nativeFeatureListApps, buildNativeListAppsInput())
	if err != nil {
		c.invalidate()
		return nil, err
	}
	apps, err := parseNativeApps(resp)
	if err != nil {
		c.invalidate()
		return nil, err
	}
	return apps, nil
}

// resolvedProcesses keeps the listprocesses response authoritative when it
// carries bundleIdentifier, and otherwise matches executable paths against
// the installed app list or falls back to the .app path component.
func (c *nativeCoreDeviceConn) resolvedProcesses() ([]nativeProcess, error) {
	processes, err := c.listProcesses()
	if err != nil {
		return nil, err
	}
	needResolve := false
	for _, proc := range processes {
		if proc.BundleID == "" || proc.BundleIDInferred {
			needResolve = true
			break
		}
	}
	if !needResolve {
		return processes, nil
	}
	apps, appErr := c.listApps()
	if appErr != nil {
		slog.Debug("native app list lookup failed; using executable path fallback", "error", appErr)
	}
	return resolveNativeProcessBundles(processes, apps), nil
}

func resolveNativeProcessBundles(processes []nativeProcess, apps []nativeApp) []nativeProcess {
	for i := range processes {
		if processes[i].BundleID != "" && !processes[i].BundleIDInferred {
			continue
		}
		for _, app := range apps {
			if app.BundleID == "" || app.Path == "" {
				continue
			}
			appPath := normalizeNativePath(app.Path)
			procPath := normalizeNativePath(processes[i].Path)
			if procPath == appPath || strings.HasPrefix(procPath, strings.TrimSuffix(appPath, "/")+"/") {
				processes[i].BundleID = app.BundleID
				processes[i].BundleIDInferred = false
				break
			}
		}
		if processes[i].BundleID == "" {
			processes[i].BundleID = bundleIDFromExecutablePath(processes[i].Path)
			processes[i].BundleIDInferred = processes[i].BundleID != ""
		}
	}
	return processes
}

func nativeAppListFromMap(m map[string]interface{}) []interface{} {
	for _, key := range []string{"apps", "applicationList", "applications"} {
		if list, ok := m[key].([]interface{}); ok {
			return list
		}
	}
	return nil
}

func parseNativeAppEntries(raw []interface{}) []nativeApp {
	apps := make([]nativeApp, 0, len(raw))
	for _, item := range raw {
		appMap, ok := item.(map[string]interface{})
		if !ok {
			continue
		}
		if nested := nativeAppListFromMap(appMap); nested != nil {
			apps = append(apps, parseNativeAppEntries(nested)...)
			continue
		}
		bundle, _ := appMap["bundleIdentifier"].(string)
		if bundle == "" {
			bundle, _ = appMap["bundleID"].(string)
		}
		if bundle == "" {
			bundle, _ = appMap["CFBundleIdentifier"].(string)
		}
		path, _ := appMap["path"].(string)
		if path == "" {
			path, _ = appMap["bundlePath"].(string)
		}
		if bundle == "" && path == "" {
			continue
		}
		apps = append(apps, nativeApp{BundleID: bundle, Path: path})
	}
	return apps
}

func parseNativeApps(resp map[string]interface{}) ([]nativeApp, error) {
	var raw []interface{}
	if output, ok := resp["CoreDevice.output"]; ok {
		switch t := output.(type) {
		case []interface{}:
			raw = t
		case map[string]interface{}:
			raw = nativeAppListFromMap(t)
		}
	}
	if raw == nil {
		raw = nativeAppListFromMap(resp)
	}
	if raw == nil {
		return nil, errors.New("CoreDevice listapps response has no apps")
	}
	return parseNativeAppEntries(raw), nil
}

func normalizeNativePath(path string) string {
	path = strings.TrimPrefix(path, "file://")
	if decoded, err := url.PathUnescape(path); err == nil {
		return decoded
	}
	return path
}

// bundleIDFromExecutablePath extracts the .app bundle name as a last-resort
// identifier when neither listprocesses nor listapps supplied bundleIdentifier.
func bundleIDFromExecutablePath(path string) string {
	path = normalizeNativePath(path)
	if path == "" {
		return ""
	}
	for _, segment := range strings.Split(path, "/") {
		if name, ok := strings.CutSuffix(segment, ".app"); ok && name != "" {
			return name
		}
	}
	return ""
}

func parseNativeProcesses(resp map[string]interface{}) ([]nativeProcess, error) {
	output, ok := resp["CoreDevice.output"].(map[string]interface{})
	if !ok {
		output = resp
	}
	rawTokens, ok := output["processTokens"].([]interface{})
	if !ok {
		rawTokens, ok = output["processes"].([]interface{})
	}
	if !ok {
		return nil, errors.New("CoreDevice listprocesses response has no processTokens")
	}
	processes := make([]nativeProcess, 0, len(rawTokens))
	for _, raw := range rawTokens {
		token, ok := raw.(map[string]interface{})
		if !ok {
			continue
		}
		pidVal, _ := axInt(token["processIdentifier"])
		if pidVal == 0 {
			pidVal, _ = axInt(token["pid"])
		}
		if pidVal == 0 {
			continue
		}
		bundleID, _ := token["bundleIdentifier"].(string)
		path := ""
		if url, ok := token["executableURL"].(map[string]interface{}); ok {
			path, _ = url["relative"].(string)
		}
		inferred := false
		if bundleID == "" {
			bundleID = bundleIDFromExecutablePath(path)
			inferred = bundleID != ""
		}
		processes = append(processes, nativeProcess{
			PID:              int(pidVal),
			BundleID:         bundleID,
			BundleIDInferred: inferred,
			Path:             path,
		})
	}
	return processes, nil
}

type nativeLocationService interface {
	StartSimulateLocation(lat, lon float64) error
	StopSimulateLocation() error
	Close()
}

var newNativeLocationService = func(device ios.DeviceEntry) (nativeLocationService, error) {
	if device.Rsd == nil || device.Rsd.GetPort(nativeLocationServiceName) <= 0 {
		// instruments uses the DVT servicehub advertised alongside RSD.
		if device.Rsd == nil || device.Rsd.GetPort("com.apple.instruments.dtservicehub") <= 0 {
			return nil, fmt.Errorf("device does not advertise %s", nativeLocationServiceName)
		}
	}
	svc, err := instruments.NewLocationSimulationService(device)
	if err != nil {
		return nil, fmt.Errorf("connect location simulation: %w", err)
	}
	return svc, nil
}

// locationServiceLocked requires lifecycleMu to be held.
func (n *iosNativeClient) locationServiceLocked() (nativeLocationService, error) {
	n.locMu.Lock()
	svc := n.location
	n.locMu.Unlock()
	if svc != nil {
		return svc, nil
	}
	device, err := n.deviceEntry()
	if err != nil {
		return nil, err
	}
	svc, err = newNativeLocationService(device)
	if err != nil {
		return nil, err
	}
	n.locMu.Lock()
	n.location = svc
	n.locMu.Unlock()
	return svc, nil
}

func (n *iosNativeClient) withLocationServiceLocked(op func(nativeLocationService) error) error {
	var lastErr error
	for attempt := 0; attempt < 2; attempt++ {
		svc, err := n.locationServiceLocked()
		if err != nil {
			lastErr = err
			_ = n.resetStateLocked()
			continue
		}
		if err := op(svc); err != nil {
			lastErr = err
			n.locMu.Lock()
			if n.location == svc {
				n.location = nil
			}
			n.locMu.Unlock()
			svc.Close()
			_ = n.resetStateLocked()
			continue
		}
		return nil
	}
	return lastErr
}

func (n *iosNativeClient) SetLocation(location DeviceLocation) error {
	if location.Altitude != nil {
		return core.ErrLocationAltitudeUnsupported
	}
	n.lifecycleMu.Lock()
	defer n.lifecycleMu.Unlock()
	if err := n.withLocationServiceLocked(func(svc nativeLocationService) error {
		return svc.StartSimulateLocation(location.Latitude, location.Longitude)
	}); err != nil {
		return fmt.Errorf("simulate location: %w", err)
	}
	n.locMu.Lock()
	n.locationPendingClear = true
	n.locMu.Unlock()
	return nil
}

func (n *iosNativeClient) ClearLocation() error {
	n.lifecycleMu.Lock()
	defer n.lifecycleMu.Unlock()
	if err := n.withLocationServiceLocked(func(svc nativeLocationService) error {
		return svc.StopSimulateLocation()
	}); err != nil {
		n.locMu.Lock()
		n.locationPendingClear = true
		n.locMu.Unlock()
		return fmt.Errorf("clear location: %w", err)
	}
	n.locMu.Lock()
	// StopSimulateLocation closes its DTX connection on success.
	n.location = nil
	n.locationPendingClear = false
	n.locMu.Unlock()
	return nil
}

func newNativeUUID() string {
	var b [16]byte
	if _, err := rand.Read(b[:]); err != nil {
		return fmt.Sprintf("uiautodev-%d", time.Now().UnixNano())
	}
	b[6] = (b[6] & 0x0f) | 0x40
	b[8] = (b[8] & 0x3f) | 0x80
	return fmt.Sprintf("%08x-%04x-%04x-%04x-%012x", b[0:4], b[4:6], b[6:8], b[8:10], b[10:16])
}
