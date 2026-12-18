package device

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"log/slog"
	"sync"
	"time"

	"github.com/danielpaulus/go-ios/ios"
	"github.com/danielpaulus/go-ios/ios/coredevice"
	"github.com/danielpaulus/go-ios/ios/instruments"
	"github.com/danielpaulus/go-ios/ios/xpc"
	"howett.net/plist"
)

const (
	nativeControlMinMajorVersion = 27

	nativeAppServiceName      = "com.apple.coredevice.appservice"
	nativeLocationServiceName = "com.apple.coredevice.locationservice"
	nativePasteboardService   = "com.apple.coredevice.pasteboardservice"
	nativeUniversalHIDName    = "com.apple.coredevice.hid.universalhidservice"
	nativeIndigoHIDName       = "com.apple.coredevice.hid.indigo"

	nativeFeatureLaunchApp     = "com.apple.coredevice.feature.launchapplication"
	nativeFeatureListProcesses = "com.apple.coredevice.feature.listprocesses"
	nativeFeatureSendSignal    = "com.apple.coredevice.feature.sendsignaltoprocess"
)

// nativeControl is the per-device control surface used for physical iOS 27+
// devices. The real implementation lives in iosNativeClient; tests replace it
// per IOSDevice.
type nativeControl interface {
	Ensure() error
	Close() error
	GetScreenSize() (int, int, error)
	GetUITree() (*Node, error)
	Tap(x, y int) error
	Swipe(x1, y1, x2, y2, durationMs int) error
	InputText(text string) error
	ClearText() error
	PressKey(keyName KeyName, metaState MetaState) error
	StartApp(appID string) (CurrentApp, error)
	StopApp(appID string) error
	CurrentApp() (CurrentApp, error)
	SetLocation(location DeviceLocation) error
	ClearLocation() error
}

var (
	nativeEnsureTunnel   = EnsureIOSUserspaceTunnelForDevice
	nativeGetDevice      = getDeviceWithRsdProvider
	nativeAXSnapshotFunc = nativeAXSnapshot

	nativeClientsMu sync.Mutex
	nativeClients   = map[string]*iosNativeClient{}
)

func sharedIOSNativeClient(udid string) *iosNativeClient {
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

	mu        sync.Mutex
	device    ios.DeviceEntry
	hasDevice bool

	hidMu    sync.Mutex
	hid      *nativeHIDClient
	coreMu   sync.Mutex
	appConn  *nativeCoreDeviceConn
	locMu    sync.Mutex
	location nativeLocationService
	pbMu     sync.Mutex
	pb       *nativePasteboardClient
	axMu     sync.Mutex
}

func (n *iosNativeClient) Ensure() error {
	n.mu.Lock()
	_, err := n.ensureDeviceLocked()
	n.mu.Unlock()
	if err == nil {
		return nil
	}
	_ = n.resetState()
	n.mu.Lock()
	defer n.mu.Unlock()
	_, err = n.ensureDeviceLocked()
	return err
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
	if port := device.Rsd.GetPort(nativeAXServiceName); port <= 0 {
		return nil, fmt.Errorf("device %s does not advertise %s", n.udid, nativeAXServiceName)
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

// resetState closes every cached connection and drops the device entry so a
// later Ensure reconnects through the tunnel. It deliberately does not hold
// n.mu while acquiring child locks: helpers take their child lock first and
// then n.mu through deviceEntry(), so the reverse order could deadlock.
func (n *iosNativeClient) resetState() []error {
	var errs []error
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
	n.locMu.Lock()
	if n.location != nil {
		if err := n.location.StopSimulateLocation(); err != nil {
			errs = append(errs, err)
		}
		n.location = nil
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
	n.mu.Lock()
	n.hasDevice = false
	n.device = ios.DeviceEntry{}
	n.mu.Unlock()
	return errs
}

func (n *iosNativeClient) hidClient() (*nativeHIDClient, error) {
	n.hidMu.Lock()
	defer n.hidMu.Unlock()
	if n.hid != nil {
		return n.hid, nil
	}
	device, err := n.deviceEntry()
	if err != nil {
		return nil, err
	}
	hid, err := newNativeHIDClient(device)
	if err != nil {
		return nil, err
	}
	n.hid = hid
	return hid, nil
}

func (n *iosNativeClient) appService() (*nativeCoreDeviceConn, error) {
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
		return nil, err
	}
	n.appConn = conn
	return conn, nil
}

func (n *iosNativeClient) GetScreenSize() (int, int, error) {
	// Read fresh bounds from the accessibility tree instead of caching: the
	// device can rotate and the old width/height would mis-normalize touches.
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

func (n *iosNativeClient) dropAppService(conn *nativeCoreDeviceConn) {
	n.coreMu.Lock()
	if n.appConn == conn {
		_ = n.appConn.Close()
		n.appConn = nil
	}
	n.coreMu.Unlock()
}

func (n *iosNativeClient) StartApp(appID string) (CurrentApp, error) {
	conn, err := n.appService()
	if err != nil {
		return CurrentApp{}, err
	}
	if _, err := conn.call(nativeFeatureLaunchApp, buildCoreDeviceLaunchInput(appID)); err != nil {
		n.dropAppService(conn)
		return CurrentApp{}, err
	}
	return CurrentApp{AppID: appID}, nil
}

func (n *iosNativeClient) StopApp(appID string) error {
	conn, err := n.appService()
	if err != nil {
		return err
	}
	processes, err := conn.listProcesses()
	if err != nil {
		n.dropAppService(conn)
		return err
	}
	stopped := false
	for _, proc := range processes {
		if proc.BundleID != appID {
			continue
		}
		if _, err := conn.call(nativeFeatureSendSignal, buildCoreDeviceSignalInput(proc.PID)); err != nil {
			n.dropAppService(conn)
			return err
		}
		stopped = true
	}
	if !stopped {
		slog.Debug("native stop app: process not running", "udid", n.udid, "app", appID)
	}
	return nil
}

func (n *iosNativeClient) CurrentApp() (CurrentApp, error) {
	_, pid, err := n.axSnapshot()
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
	processes, err := conn.listProcesses()
	if err != nil {
		n.dropAppService(conn)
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

type nativeCoreDeviceConn struct {
	conn     *xpc.Connection
	deviceID string
	callMu   sync.Mutex
}

func newNativeCoreDeviceConn(device ios.DeviceEntry, service string) (*nativeCoreDeviceConn, error) {
	if device.Rsd == nil || device.Rsd.GetPort(service) <= 0 {
		return nil, fmt.Errorf("device does not advertise %s", service)
	}
	conn, err := ios.ConnectToXpcServiceTunnelIface(device, service)
	if err != nil {
		return nil, fmt.Errorf("connect %s: %w", service, err)
	}
	return &nativeCoreDeviceConn{conn: conn, deviceID: newNativeUUID()}, nil
}

func (c *nativeCoreDeviceConn) Close() error {
	if c.conn == nil {
		return nil
	}
	return c.conn.Close()
}

func (c *nativeCoreDeviceConn) call(feature string, input map[string]interface{}) (map[string]interface{}, error) {
	// xpc.Connection has no internal write lock. CoreDevice replies carry no
	// request id, so Send+Receive must be one atomic exchange per connection.
	c.callMu.Lock()
	defer c.callMu.Unlock()
	req := coredevice.BuildRequest(c.deviceID, feature, input)
	if err := c.conn.Send(req, xpc.HeartbeatRequestFlag); err != nil {
		return nil, fmt.Errorf("send %s: %w", feature, err)
	}
	resp, err := c.conn.ReceiveOnServerClientStream()
	if err != nil {
		return nil, fmt.Errorf("receive %s: %w", feature, err)
	}
	if e, ok := resp["CoreDevice.error"]; ok {
		return nil, fmt.Errorf("CoreDevice %s failed: %v", feature, e)
	}
	return resp, nil
}

type nativeProcess struct {
	PID      int
	BundleID string
	Path     string
}

func (c *nativeCoreDeviceConn) listProcesses() ([]nativeProcess, error) {
	resp, err := c.call(nativeFeatureListProcesses, map[string]interface{}{})
	if err != nil {
		return nil, err
	}
	return parseNativeProcesses(resp)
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
		processes = append(processes, nativeProcess{
			PID:      int(pidVal),
			BundleID: bundleID,
			Path:     path,
		})
	}
	return processes, nil
}

type nativeLocationService interface {
	StartSimulateLocation(lat, lon float64) error
	StopSimulateLocation() error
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

func (n *iosNativeClient) SetLocation(location DeviceLocation) error {
	n.locMu.Lock()
	defer n.locMu.Unlock()
	if n.location == nil {
		device, err := n.deviceEntry()
		if err != nil {
			return err
		}
		svc, err := newNativeLocationService(device)
		if err != nil {
			return err
		}
		n.location = svc
	}
	if err := n.location.StartSimulateLocation(location.Latitude, location.Longitude); err != nil {
		_ = n.location.StopSimulateLocation()
		n.location = nil
		return fmt.Errorf("simulate location: %w", err)
	}
	return nil
}

func (n *iosNativeClient) ClearLocation() error {
	n.locMu.Lock()
	defer n.locMu.Unlock()
	if n.location == nil {
		device, err := n.deviceEntry()
		if err != nil {
			return err
		}
		svc, err := newNativeLocationService(device)
		if err != nil {
			return err
		}
		n.location = svc
	}
	svc := n.location
	n.location = nil
	return svc.StopSimulateLocation()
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
