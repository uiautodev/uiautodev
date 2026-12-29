package ios

import (
	"bufio"
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/pkg/errors"
	"github.com/uiautodev/uiautodev/webserver/device/internal/core"
	"github.com/uiautodev/uiautodev/webserver/device/internal/executil"
)

// vphone (https://github.com/Lakr233/vphone-cli) runs virtual iPhones on
// Apple Silicon Macs through Virtualization.framework. Each VM exposes its
// guest through a per-machine Unix socket, ~/.vphone/machines/<name>/vphone.sock,
// which takes one JSON request per connection and answers one JSON line. The
// guest control service (vphoned) serves taps, swipes, keys, text, clipboard,
// screenshots and accessibility trees, so a vphone machine is a fully
// automatable iOS device without WebDriverAgent.

// DetectVPhoneLibraryRoot returns the library root from VPHONE_LIBRARY_ROOT or
// the Launchpad default, ignoring settings overrides.
func DetectVPhoneLibraryRoot() string {
	if root := os.Getenv("VPHONE_LIBRARY_ROOT"); root != "" {
		return root
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return ""
	}
	return filepath.Join(home, ".vphone", "machines")
}

var (
	vphonePathMu               sync.RWMutex
	vphoneCLIOverride          string
	vphoneLibraryRootOverride  string
	vphoneLaunchpadCLIOverride string
)

// SetVPhonePaths overrides the auto-detected vphone CLI, machine library and
// Launchpad CLI paths (empty values restore auto-detection / env defaults).
func SetVPhonePaths(cli, libraryRoot, launchpadCLI string) {
	vphonePathMu.Lock()
	vphoneCLIOverride = strings.TrimSpace(cli)
	vphoneLibraryRootOverride = strings.TrimSpace(libraryRoot)
	vphoneLaunchpadCLIOverride = strings.TrimSpace(launchpadCLI)
	vphonePathMu.Unlock()
}

// DetectVPhoneLaunchpadCLIPath finds the Launchpad CLI shipped inside the app.
func DetectVPhoneLaunchpadCLIPath() string {
	candidates := []string{
		"/Applications/vphone-launchpad.app/Contents/MacOS/vphone-launchpad-cli",
		"/Applications/VPhone Launchpad.app/Contents/MacOS/vphone-launchpad-cli",
	}
	if home, err := os.UserHomeDir(); err == nil && home != "" {
		candidates = append(candidates,
			filepath.Join(home, "Applications", "vphone-launchpad.app", "Contents", "MacOS", "vphone-launchpad-cli"),
			filepath.Join(home, "Downloads", "vphone-launchpad.app", "Contents", "MacOS", "vphone-launchpad-cli"),
		)
	}
	for _, candidate := range candidates {
		if info, err := os.Stat(candidate); err == nil && !info.IsDir() {
			return candidate
		}
	}
	if path, err := exec.LookPath("vphone-launchpad-cli"); err == nil {
		return path
	}
	return ""
}

// VPhoneLaunchpadCLIPath returns the configured override or auto-detected path.
func VPhoneLaunchpadCLIPath() string {
	vphonePathMu.RLock()
	override := vphoneLaunchpadCLIOverride
	vphonePathMu.RUnlock()
	if override != "" {
		if info, err := os.Stat(override); err == nil && !info.IsDir() {
			return override
		}
		return ""
	}
	return DetectVPhoneLaunchpadCLIPath()
}

// VPhoneLibraryRoot returns the configured override, $VPHONE_LIBRARY_ROOT, or
// the Launchpad default (~/.vphone/machines).
func VPhoneLibraryRoot() string {
	vphonePathMu.RLock()
	override := vphoneLibraryRootOverride
	vphonePathMu.RUnlock()
	if override != "" {
		return override
	}
	return DetectVPhoneLibraryRoot()
}

// vphoneSocketPath returns the control socket of one VM bundle.
func vphoneSocketPath(name string) string {
	return filepath.Join(VPhoneLibraryRoot(), name, "vphone.sock")
}

// VPhoneMachine describes one VM bundle as reported by `vphone-cli vm list --json`.
type VPhoneMachine struct {
	Name          string         `json:"name"`
	UDID          string         `json:"udid"`
	Device        string         `json:"device"`
	CPUCount      int            `json:"cpuCount"`
	MemoryMB      int            `json:"memoryMB"`
	DiskSizeBytes int64          `json:"diskSizeBytes"`
	RestoreInfo   VPhoneFirmware `json:"restoreInfo"`
	Network       VPhoneNetwork  `json:"network"`
}

type VPhoneFirmware struct {
	Device  string      `json:"device"`
	Variant string      `json:"variant"`
	IOS     VPhoneBuild `json:"ios"`
	CloudOS VPhoneBuild `json:"cloudOS"`
}

type VPhoneBuild struct {
	Version string `json:"version"`
	Build   string `json:"build"`
}

type VPhoneNetwork struct {
	Mode       string `json:"mode"`
	MACAddress string `json:"macAddress"`
}

// VPhoneRunState enumerates the states a VM bundle can be observed in.
type VPhoneRunState string

const (
	VPhoneRunning VPhoneRunState = "running"
	VPhoneStopped VPhoneRunState = "stopped"
)

// Valid reports whether the state is one of the known values.
func (s VPhoneRunState) Valid() bool {
	switch s {
	case VPhoneRunning, VPhoneStopped:
		return true
	default:
		return false
	}
}

// vphoneCLIBundleDir is where Launchpad installs the VPhone.bundle that owns
// the vphone-cli binary. Tests override it with VPHONE_BUNDLE_DIR because the
// real path under /Library is root-owned.
func vphoneCLIBundleDir() string {
	if dir := os.Getenv("VPHONE_BUNDLE_DIR"); dir != "" {
		return dir
	}
	return "/Library/Application Support/vphone-launchpad/Bundles"
}

// DetectVPhoneCLIPath returns the newest vphone-cli inside the installed
// bundles, or "" when Launchpad has not installed one. Bundle directories are
// dotted version numbers, compared numerically so 2.19.0 beats 2.9.0.
func DetectVPhoneCLIPath() string {
	base := vphoneCLIBundleDir()
	entries, err := os.ReadDir(base)
	if err != nil {
		return ""
	}
	best := ""
	bestVersion := ""
	for _, entry := range entries {
		if !entry.IsDir() {
			continue
		}
		candidate := filepath.Join(base, entry.Name(), "VPhone.bundle", "Contents", "MacOS", "vphone-cli")
		if info, err := os.Stat(candidate); err != nil || info.IsDir() {
			continue
		}
		if best == "" || compareVersionStrings(entry.Name(), bestVersion) > 0 {
			best = candidate
			bestVersion = entry.Name()
		}
	}
	return best
}

// VPhoneCLIPath returns the configured override when it points at a file, or
// the newest auto-detected vphone-cli from the installed Launchpad bundles.
func VPhoneCLIPath() string {
	vphonePathMu.RLock()
	override := vphoneCLIOverride
	vphonePathMu.RUnlock()
	if override != "" {
		if info, err := os.Stat(override); err == nil && !info.IsDir() {
			return override
		}
		return ""
	}
	return DetectVPhoneCLIPath()
}

// compareVersionStrings orders dotted version directory names numerically.
// Segments that are not plain numbers compare as strings.
func compareVersionStrings(a, b string) int {
	partsA := strings.Split(a, ".")
	partsB := strings.Split(b, ".")
	for i := 0; i < len(partsA) || i < len(partsB); i++ {
		var pa, pb string
		if i < len(partsA) {
			pa = partsA[i]
		}
		if i < len(partsB) {
			pb = partsB[i]
		}
		na, errA := strconv.Atoi(pa)
		nb, errB := strconv.Atoi(pb)
		switch {
		case errA == nil && errB == nil:
			if na != nb {
				if na < nb {
					return -1
				}
				return 1
			}
		case pa != pb:
			if pa < pb {
				return -1
			}
			return 1
		}
	}
	return 0
}

// vphoneMachineListTTL amortizes `vphone-cli vm list --json` runs: device
// detail requests poll Info(), which would otherwise spawn the CLI each time.
const vphoneMachineListTTL = 5 * time.Second

type vphoneMachineListEntry struct {
	key      string
	fetched  time.Time
	machines []VPhoneMachine
	err      error
}

var (
	vphoneMachineListMu    sync.Mutex
	vphoneMachineListCache *vphoneMachineListEntry
)

// listVPhoneMachines runs `vphone-cli vm list --json` when the CLI is available.
func listVPhoneMachines(ctx context.Context) ([]VPhoneMachine, error) {
	args := vphoneRootArgs([]string{"vm", "list", "--json"})
	output, err := execVPhoneCLI(ctx, args...)
	if err != nil {
		return nil, err
	}
	var machines []VPhoneMachine
	if err := json.Unmarshal([]byte(output), &machines); err != nil {
		return nil, errors.Wrap(err, "parse vphone machine list")
	}
	return machines, nil
}

// listVPhoneMachinesCached returns the machine list from a short-lived cache
// scoped to the CLI bundle and machine library in use.
func listVPhoneMachinesCached(ctx context.Context) ([]VPhoneMachine, error) {
	key := vphoneCLIBundleDir() + "\x00" + VPhoneLibraryRoot()
	vphoneMachineListMu.Lock()
	if entry := vphoneMachineListCache; entry != nil && entry.key == key && time.Since(entry.fetched) < vphoneMachineListTTL {
		machines, err := entry.machines, entry.err
		vphoneMachineListMu.Unlock()
		return machines, err
	}
	vphoneMachineListMu.Unlock()

	machines, err := listVPhoneMachines(ctx)
	vphoneMachineListMu.Lock()
	vphoneMachineListCache = &vphoneMachineListEntry{key: key, fetched: time.Now(), machines: machines, err: err}
	vphoneMachineListMu.Unlock()
	return machines, err
}

// vphoneProbeTimeout bounds the control-socket ping that decides whether a
// machine is listed as a connected device. It matches the health-check budget
// so a busy host or guest does not transiently de-list a running machine.
var vphoneProbeTimeout = 5 * time.Second

// vphoneRunningSerialsTTL matches the machine-list cache so discovering a
// newly started or stopped VM stays just as responsive while frequent device
// list polls do not ping every machine each time.
const vphoneRunningSerialsTTL = 5 * time.Second

type vphoneRunningSerialsEntry struct {
	key     string
	fetched time.Time
	serials []string
	err     error
}

var (
	vphoneRunningSerialsMu    sync.Mutex
	vphoneRunningSerialsCache *vphoneRunningSerialsEntry
)

// listRunningVPhoneSerials returns the UDIDs of the machines that are running.
// A machine's per-machine usbmuxd socket is not registered with the system
// usbmuxd, so the device list cannot rely on macOS to surface it; probing the
// control socket is the only reliable running signal. Results are cached for a
// few seconds and concurrent callers wait for one probe instead of piling up
// probes on a slow or stalled guest.
func listRunningVPhoneSerials(ctx context.Context) ([]string, error) {
	key := vphoneCLIBundleDir() + "\x00" + VPhoneLibraryRoot()
	vphoneRunningSerialsMu.Lock()
	defer vphoneRunningSerialsMu.Unlock()
	if entry := vphoneRunningSerialsCache; entry != nil && entry.key == key && time.Since(entry.fetched) < vphoneRunningSerialsTTL {
		return entry.serials, entry.err
	}

	serials, err := probeRunningVPhoneSerials(ctx)
	if ctxErr := ctx.Err(); ctxErr != nil {
		// Never cache a probe interrupted by the caller.
		return nil, ctxErr
	}
	vphoneRunningSerialsCache = &vphoneRunningSerialsEntry{
		key:     key,
		fetched: time.Now(),
		serials: serials,
		err:     err,
	}
	return serials, err
}

// probeRunningVPhoneSerials pings every machine's control socket concurrently.
func probeRunningVPhoneSerials(ctx context.Context) ([]string, error) {
	if VPhoneCLIPath() == "" {
		return nil, nil
	}
	machines, err := listVPhoneMachinesCached(ctx)
	if err != nil {
		return nil, err
	}
	running := make([]bool, len(machines))
	var wg sync.WaitGroup
	for i, machine := range machines {
		if machine.UDID == "" || machine.Name == "" {
			continue
		}
		wg.Add(1)
		go func(index int, machine VPhoneMachine) {
			defer wg.Done()
			running[index] = vphoneMachineRunning(ctx, machine)
		}(i, machine)
	}
	wg.Wait()
	if err := ctx.Err(); err != nil {
		return nil, err
	}

	serials := make([]string, 0, len(machines))
	for i, machine := range machines {
		if running[i] {
			serials = append(serials, machine.UDID)
		}
	}
	return serials, nil
}

// vphoneMachineRunning reports whether the machine's control socket answers.
// It builds the client directly because the machine list already resolved the
// socket path, and a stopped machine's missing socket fails right away while a
// stale one is bounded by vphoneProbeTimeout.
func vphoneMachineRunning(ctx context.Context, machine VPhoneMachine) bool {
	client := &VPhoneClient{udid: machine.UDID, socketPath: vphoneSocketPath(machine.Name)}
	return vphonePing(ctx, client)
}

// vphonePing sends the machine-socket ping under the shared probe timeout.
func vphonePing(ctx context.Context, client *VPhoneClient) bool {
	pingCtx, cancel := context.WithTimeout(ctx, vphoneProbeTimeout)
	defer cancel()
	return client.Ping(pingCtx) == nil
}

// vphoneSocketAlive reports whether the machine's control socket answers ping.
func vphoneSocketAlive(udid string) bool {
	client, err := NewVPhoneClient(udid)
	if err != nil {
		return false
	}
	return vphonePing(context.Background(), client)
}

// ErrVPhoneNotRunning reports a vphone machine that is not answering, usually
// because its VM is stopped. Launchpad owns starting machines; uiautodev only
// talks to machines that are already running.
var ErrVPhoneNotRunning = errors.New("vphone machine is not running; start it from vphone-launchpad")

// CheckVPhoneRunning verifies the machine's machine socket answers.
func CheckVPhoneRunning(udid string) error {
	if vphoneSocketAlive(udid) {
		return nil
	}
	return ErrVPhoneNotRunning
}

// vphoneCacheKey scopes a cached UDID lookup to the installed CLI and machine
// library, so a different VPHONE_BUNDLE_DIR or VPHONE_LIBRARY_ROOT never reads
// another installation's answer.
func vphoneCacheKey(udid string) string {
	return vphoneCLIBundleDir() + "\x00" + VPhoneLibraryRoot() + "\x00" + udid
}

// vphoneUDIDCache remembers which usbmuxd serials belong to vphone machines,
// because resolving the machine list on every request costs a CLI run.
var vphoneUDIDCache sync.Map // vphoneCacheKey(udid) -> bool

// IsVPhoneDevice reports whether the UDID is owned by a vphone machine. Hits
// are cached for the life of the process; misses are only served from the
// short-lived machine-list cache, so a UDID absent from one list (the CLI
// hiccuping, the machine created after the first query) is re-resolved once the
// list changes instead of being pinned false forever.
func IsVPhoneDevice(udid string) bool {
	key := vphoneCacheKey(udid)
	if cached, ok := vphoneUDIDCache.Load(key); ok {
		return cached.(bool)
	}
	if VPhoneCLIPath() == "" {
		// Without Launchpad installed there is no vphone support; do not
		// cache the miss so installing it later works without a restart.
		return false
	}
	machines, err := listVPhoneMachinesCached(context.Background())
	if err != nil {
		// The CLI exists but failed transiently; cache briefly via the list
		// cache and retry on the next request instead of pinning false.
		return false
	}
	for _, machine := range machines {
		vphoneUDIDCache.Store(vphoneCacheKey(machine.UDID), true)
		if machine.UDID == udid {
			return true
		}
	}
	// Do not cache the miss: an unknown UDID is usually a physical device, and
	// caching it would (a) leak one cache entry per physical device and (b)
	// permanently misroute a vphone UDID that was queried before its machine
	// existed. The machine-list cache below already dedupes CLI runs, so the
	// repeat lookups cost nothing.
	return false
}

// vphoneRPCTimeout bounds one interactive machine-socket request. App installs
// pass their own deadline because signing a large bundle takes longer.
const vphoneRPCTimeout = 60 * time.Second

// VPhoneClient speaks the vphone.sock protocol: one JSON request per
// connection, one JSON reply. The socket serializes access on the host side,
// so no client-side locking is needed beyond what the callers do.
type VPhoneClient struct {
	udid       string
	socketPath string
}

// NewVPhoneClient builds a client for the machine that owns the UDID. The
// UDID-to-machine mapping is resolved through the machine list; machines keep
// their UDID for their whole life, so the answer is stable.
func NewVPhoneClient(udid string) (*VPhoneClient, error) {
	name, err := vphoneMachineName(udid)
	if err != nil {
		return nil, err
	}
	return &VPhoneClient{udid: udid, socketPath: vphoneSocketPath(name)}, nil
}

// vphoneMachineNameMu serializes the machine-list lookup that fills the cache;
// every request constructs a fresh client, so the first requests of a burst
// would otherwise each run the CLI.
var vphoneMachineNameMu sync.Mutex

// vphoneMachineNames caches UDID -> machine name per machine library. The
// socket path is derived from the name, so entries are only written after a
// machine-list lookup confirmed the machine.
var vphoneMachineNames sync.Map // vphoneCacheKey(udid) -> machine name

func vphoneMachineName(udid string) (string, error) {
	key := vphoneCacheKey(udid)
	if name, ok := vphoneMachineNames.Load(key); ok {
		return name.(string), nil
	}
	vphoneMachineNameMu.Lock()
	defer vphoneMachineNameMu.Unlock()

	// Another goroutine may have filled the cache while we waited.
	if name, ok := vphoneMachineNames.Load(key); ok {
		return name.(string), nil
	}
	machine, err := vphoneMachineFromList(context.Background(), udid)
	if err != nil {
		return "", err
	}
	vphoneMachineNames.Store(key, machine.Name)
	return machine.Name, nil
}

// vphoneRequest is one machine-socket request. Only t and, for rpc, the
// method and params vary.
type vphoneRequest struct {
	T      string         `json:"t"`
	Method string         `json:"method,omitempty"`
	Params map[string]any `json:"params,omitempty"`
}

// vphonePushRequest streams one host file into the guest at path.
type vphonePushRequest struct {
	T     string `json:"t"`
	Local string `json:"local"`
	Path  string `json:"path"`
}

// vphoneReply is the single JSON line the socket answers with.
type vphoneReply struct {
	OK     bool            `json:"ok"`
	Error  string          `json:"error,omitempty"`
	Result json.RawMessage `json:"result,omitempty"`
}

// call sends one request and decodes the reply. Each request opens its own
// connection because the socket serves exactly one request per connection.
func (c *VPhoneClient) call(ctx context.Context, req any, out any) error {
	if _, err := os.Stat(c.socketPath); err != nil {
		return errors.Wrapf(err, "vphone socket %s", c.socketPath)
	}
	var d net.Dialer
	conn, err := d.DialContext(ctx, "unix", c.socketPath)
	if err != nil {
		return errors.Wrap(err, "connect vphone socket")
	}
	defer conn.Close()

	// Fail fast when the context is canceled while waiting for the reply.
	// The deferred close also stops the watcher on every early return.
	done := make(chan struct{})
	defer close(done)
	go func() {
		select {
		case <-ctx.Done():
			conn.Close()
		case <-done:
		}
	}()

	payload, err := json.Marshal(req)
	if err != nil {
		return errors.Wrap(err, "encode vphone request")
	}
	if _, err := conn.Write(append(payload, '\n')); err != nil {
		return errors.Wrap(err, "write vphone request")
	}

	line, err := bufio.NewReader(conn).ReadString('\n')
	if err != nil {
		return errors.Wrap(err, "read vphone reply")
	}
	var reply vphoneReply
	if err := json.Unmarshal([]byte(line), &reply); err != nil {
		return errors.Wrapf(err, "decode vphone reply: %s", strings.TrimSpace(line))
	}
	if !reply.OK {
		if rpc, ok := req.(vphoneRequest); ok && rpc.Method != "" {
			return fmt.Errorf("vphone %s failed: %s", rpc.Method, reply.Error)
		}
		return fmt.Errorf("vphone request failed: %s", reply.Error)
	}
	if out == nil || len(reply.Result) == 0 || string(reply.Result) == "null" {
		return nil
	}
	if err := json.Unmarshal(reply.Result, out); err != nil {
		return errors.Wrapf(err, "decode vphone result")
	}
	return nil
}

// rpc calls a vphoned method with arbitrary params and decodes the result.
func (c *VPhoneClient) rpc(ctx context.Context, method string, params map[string]any, out any) error {
	return c.call(ctx, vphoneRequest{T: "rpc", Method: method, Params: params}, out)
}

// Ping checks that vphoned answers.
func (c *VPhoneClient) Ping(ctx context.Context) error {
	return c.call(ctx, vphoneRequest{T: "ping"}, nil)
}

// vphoneScreen is the device.screen reply: the screen in points plus scale.
type vphoneScreen struct {
	Width     int  `json:"width"`
	Height    int  `json:"height"`
	Scale     int  `json:"scale"`
	Locked    bool `json:"locked"`
	ScreenOff bool `json:"screen_off"`
}

// ScreenSize returns the screen in points.
func (c *VPhoneClient) ScreenSize(ctx context.Context) (vphoneScreen, error) {
	var screen vphoneScreen
	err := c.rpc(ctx, "device.screen", map[string]any{}, &screen)
	return screen, err
}

// The machine socket injects host-level HID events, the same path the VM
// window's own mouse and keyboard take ("t":"tap"/"swipe"/"key"). Coordinates
// are screen pixels, and screen:false stops the host from attaching a preview
// screenshot to every reply. Guest-side accessibility is not involved, so HID
// input keeps working where vphoned's input methods cannot verify the
// foreground app.
type vphoneHIDTap struct {
	T      string `json:"t"`
	X      int    `json:"x"`
	Y      int    `json:"y"`
	Screen bool   `json:"screen"`
}

type vphoneHIDSwipe struct {
	T      string `json:"t"`
	X1     int    `json:"x1"`
	Y1     int    `json:"y1"`
	X2     int    `json:"x2"`
	Y2     int    `json:"y2"`
	MS     int    `json:"ms,omitempty"`
	Screen bool   `json:"screen"`
}

type vphoneHIDKey struct {
	T      string `json:"t"`
	Name   string `json:"name"`
	Screen bool   `json:"screen"`
}

// TapPixels taps a screen pixel on the guest through HID.
func (c *VPhoneClient) TapPixels(ctx context.Context, x, y int) error {
	return c.call(ctx, vphoneHIDTap{T: "tap", X: x, Y: y}, nil)
}

// SwipePixels swipes between screen pixels on the guest through HID.
func (c *VPhoneClient) SwipePixels(ctx context.Context, x1, y1, x2, y2, durationMs int) error {
	return c.call(ctx, vphoneHIDSwipe{T: "swipe", X1: x1, Y1: y1, X2: x2, Y2: y2, MS: durationMs}, nil)
}

// VPhoneTouchPhase is one phase of a streaming single-finger touch gesture.
type VPhoneTouchPhase string

const (
	VPhoneTouchDown VPhoneTouchPhase = "down"
	VPhoneTouchMove VPhoneTouchPhase = "move"
	VPhoneTouchUp   VPhoneTouchPhase = "up"
)

// Valid reports whether vphoned's input.touch accepts the phase.
func (p VPhoneTouchPhase) Valid() bool {
	switch p {
	case VPhoneTouchDown, VPhoneTouchMove, VPhoneTouchUp:
		return true
	default:
		return false
	}
}

// Touch injects one phase of a single-finger touch sequence. Coordinates are
// 0..1 fractions of the screen. Each call becomes a HID digitizer event in the
// guest immediately, so a live view drag follows the pointer while it moves
// instead of replaying the whole gesture after release.
func (c *VPhoneClient) Touch(ctx context.Context, phase VPhoneTouchPhase, x, y float64) error {
	if !phase.Valid() {
		return fmt.Errorf("invalid touch phase %q", phase)
	}
	return c.rpc(ctx, "input.touch", map[string]any{
		"phase":      phase,
		"x":          x,
		"y":          y,
		"normalized": true,
	}, nil)
}

// HIDKey presses one HID key. Hardware names (home, power, volup, voldown,
// side) go to the host HID; any other name is passed to vphoned's input.key.
func (c *VPhoneClient) HIDKey(ctx context.Context, name string) error {
	return c.call(ctx, vphoneHIDKey{T: "key", Name: name}, nil)
}

// vphoneKeyNames maps uiautodev logical keys to vphoned key names. vphoned
// accepts HID names such as return, tab, escape, space, delete, the arrow keys
// and letters; unknown names fail with "unknown key".
var vphoneKeyNames = map[core.KeyName]string{
	core.KeyBackspace: "delete",
	core.KeyDelete:    "delete",
	core.KeyTab:       "tab",
	core.KeySpace:     "space",
	core.KeyEnter:     "return",
	core.KeyEscape:    "escape",
	core.KeyPageUp:    "pageup",
	core.KeyPageDown:  "pagedown",
	core.KeyDpadUp:    "up",
	core.KeyDpadDown:  "down",
	core.KeyDpadLeft:  "left",
	core.KeyDpadRight: "right",
}

// vphoneHIDButtons maps uiautodev logical keys to the machine socket's
// hardware HID keys. Everything else is a keyboard key name.
var vphoneHIDButtons = map[core.KeyName]string{
	core.KeyHome:  "home",
	core.KeyPower: "power",
}

// vphoneVolumeButtons maps volume keys to vphoned's input.button. The machine
// socket's volup/voldown HID keys are accepted but do not reach the guest audio
// route, while input.button injects the same hardware HID events successfully.
var vphoneVolumeButtons = map[core.KeyName]string{
	core.KeyVolumeUp:   "volume-up",
	core.KeyVolumeDown: "volume-down",
}

// vphoneKeyName maps a logical keyboard key to the name the machine socket
// forwards to vphoned's input.key. That accepts HID-style names plus single
// letters; digits and punctuation are not key names there.
func vphoneKeyName(keyName core.KeyName) (string, error) {
	if name, ok := vphoneKeyNames[keyName]; ok {
		return name, nil
	}
	if len(keyName) == 1 && keyName[0] >= 'a' && keyName[0] <= 'z' {
		return string(keyName), nil
	}
	return "", fmt.Errorf("unsupported key %s on vphone", keyName)
}

// vphoneTypedKeys maps logical keys that vphoned's input.key does not name
// (digits and punctuation) to the character typed without and with Shift.
// Typing those keys through input.type keeps the same characters other
// platforms produce with a US keyboard layout.
var vphoneTypedKeys = map[core.KeyName][2]string{
	core.KeyName("0"):    {"0", ")"},
	core.KeyName("1"):    {"1", "!"},
	core.KeyName("2"):    {"2", "@"},
	core.KeyName("3"):    {"3", "#"},
	core.KeyName("4"):    {"4", "$"},
	core.KeyName("5"):    {"5", "%"},
	core.KeyName("6"):    {"6", "^"},
	core.KeyName("7"):    {"7", "&"},
	core.KeyName("8"):    {"8", "*"},
	core.KeyName("9"):    {"9", "("},
	core.KeyComma:        {",", "<"},
	core.KeyPeriod:       {".", ">"},
	core.KeyMinus:        {"-", "_"},
	core.KeyEquals:       {"=", "+"},
	core.KeySemicolon:    {";", ":"},
	core.KeyQuote:        {"'", "\""},
	core.KeySlash:        {"/", "?"},
	core.KeyBackslash:    {"\\", "|"},
	core.KeyLeftBracket:  {"[", "{"},
	core.KeyRightBracket: {"]", "}"},
	core.KeyBackquote:    {"`", "~"},
	core.KeyPlus:         {"+", "+"},
	core.KeyAt:           {"@", "@"},
}

// vphoneHasShift reports whether metaState holds either Shift key.
func vphoneHasShift(metaState core.MetaState) bool {
	return metaState&(core.MetaShift|core.MetaShiftLeft|core.MetaShiftRight) != 0
}

// vphoneHasNonShiftModifier reports whether metaState holds any modifier other
// than Shift. Typed characters cannot carry those combinations.
func vphoneHasNonShiftModifier(metaState core.MetaState) bool {
	return metaState&(core.MetaCtrl|core.MetaCtrlLeft|core.MetaCtrlRight|
		core.MetaAlt|core.MetaAltLeft|core.MetaAltRight|
		core.MetaMeta|core.MetaMetaLeft|core.MetaMetaRight) != 0
}

// vphoneModifierNames converts a meta state into the modifier names vphoned
// combines in input.key names, such as "shift+cmd+a". The order matches the
// simulator runner's modifier order.
func vphoneModifierNames(metaState core.MetaState) []string {
	mods := make([]string, 0, 4)
	if metaState&(core.MetaCtrl|core.MetaCtrlLeft|core.MetaCtrlRight) != 0 {
		mods = append(mods, "ctrl")
	}
	if metaState&(core.MetaAlt|core.MetaAltLeft|core.MetaAltRight) != 0 {
		mods = append(mods, "option")
	}
	if metaState&(core.MetaShift|core.MetaShiftLeft|core.MetaShiftRight) != 0 {
		mods = append(mods, "shift")
	}
	if metaState&(core.MetaMeta|core.MetaMetaLeft|core.MetaMetaRight) != 0 {
		mods = append(mods, "cmd")
	}
	return mods
}

// PressKey presses one hardware button or keyboard key through HID. Hardware
// buttons adjust volume and wake the screen like the physical buttons do;
// keyboard keys combine held modifiers into the key name ("shift+cmd+a").
func (c *VPhoneClient) PressKey(ctx context.Context, keyName core.KeyName, metaState core.MetaState) error {
	if button, ok := vphoneHIDButtons[keyName]; ok {
		if metaState != core.MetaNone {
			return fmt.Errorf("hardware button %s does not support modifiers on vphone", keyName)
		}
		return c.HIDKey(ctx, button)
	}
	if button, ok := vphoneVolumeButtons[keyName]; ok {
		if metaState != core.MetaNone {
			return fmt.Errorf("hardware button %s does not support modifiers on vphone", keyName)
		}
		return c.rpc(ctx, "input.button", map[string]any{"name": button}, nil)
	}
	if chars, ok := vphoneTypedKeys[keyName]; ok {
		if vphoneHasNonShiftModifier(metaState) {
			return fmt.Errorf("unsupported key %s with modifiers on vphone", keyName)
		}
		char := chars[0]
		if vphoneHasShift(metaState) {
			char = chars[1]
		}
		return c.InputText(ctx, char)
	}
	name, err := vphoneKeyName(keyName)
	if err != nil {
		return err
	}
	if mods := vphoneModifierNames(metaState); len(mods) > 0 {
		name = strings.Join(append(mods, name), "+")
	}
	return c.HIDKey(ctx, name)
}

// InputText types text into the focused field through key events.
func (c *VPhoneClient) InputText(ctx context.Context, text string) error {
	if text == "" {
		return nil
	}
	return c.rpc(ctx, "input.type", map[string]any{"text": text}, nil)
}

// ClearText clears the focused field by pressing delete repeatedly. The field
// length is unknown, so a fixed generous count is sent like WDA does.
func (c *VPhoneClient) ClearText(ctx context.Context) error {
	const deleteCount = 50
	params := map[string]any{"name": "delete"}
	for i := 0; i < deleteCount; i++ {
		if err := c.rpc(ctx, "input.key", params, nil); err != nil {
			return err
		}
	}
	return nil
}

// Screenshot captures the screen and returns JPEG bytes. A positive max
// dimension scales the longer side down and quality (0.1 to 1.0, 0 for the
// guest default) sets the JPEG quality; both make streaming frames smaller at
// the cost of a guest-side re-encode.
func (c *VPhoneClient) Screenshot(ctx context.Context, maxDimension int, quality float64) ([]byte, error) {
	params := map[string]any{}
	if maxDimension > 0 {
		params["max_dimension"] = maxDimension
	}
	if quality > 0 {
		params["quality"] = quality
	}
	var result struct {
		Data string `json:"data"`
	}
	if err := c.rpc(ctx, "screen.screenshot", params, &result); err != nil {
		return nil, err
	}
	data, err := base64.StdEncoding.DecodeString(result.Data)
	if err != nil {
		return nil, errors.Wrap(err, "decode vphone screenshot")
	}
	if len(data) == 0 {
		return nil, errors.New("vphone returned an empty screenshot")
	}
	return data, nil
}

// vphoneRect is a frame in screen points.
type vphoneRect struct {
	X      float64 `json:"x"`
	Y      float64 `json:"y"`
	Width  float64 `json:"width"`
	Height float64 `json:"height"`
}

// vphoneUITreeElement is one node of the nested ui.tree result. Repeated nodes
// carry only ref (and cycle) and omit the element fields. The legacy flat
// result reuses the same shape plus value, enabled and clickable.
type vphoneUITreeElement struct {
	ID             string                `json:"id"`
	Label          string                `json:"label"`
	Value          string                `json:"value"`
	Identifier     string                `json:"identifier"`
	Role           string                `json:"role"`
	Frame          *vphoneRect           `json:"frame"`
	Children       []vphoneUITreeElement `json:"children"`
	ChildrenStatus string                `json:"children_status"`
	ParentVerified *bool                 `json:"parent_verified"`
	Ref            string                `json:"ref"`
	Cycle          *bool                 `json:"cycle"`
	// Enabled is a pointer so elements that omit the field are not reported
	// as disabled; only a present "enabled": false marks a disabled element.
	Enabled   *bool `json:"enabled"`
	Clickable bool  `json:"clickable"`
}

type vphoneUITree struct {
	Format   string                `json:"format"`
	Status   string                `json:"status"`
	Roots    []vphoneUITreeElement `json:"roots"`
	Elements []vphoneUITreeElement `json:"elements"`
}

// UITree returns the accessibility hierarchy of the frontmost app. vphoned
// serves a flat element list by default and only preserves nesting when the
// request opts in with nested=true.
func (c *VPhoneClient) UITree(ctx context.Context, maxElements int) (*core.Node, error) {
	params := map[string]any{"nested": true}
	if maxElements > 0 {
		params["max_elements"] = maxElements
	}
	var tree vphoneUITree
	if err := c.rpc(ctx, "ui.tree", params, &tree); err != nil {
		return nil, err
	}
	switch {
	case tree.Format == "nested" && (len(tree.Roots) > 0 || tree.Elements == nil):
		return vphoneTreeToNode(&tree), nil
	case tree.Format == "nested" && tree.Elements != nil:
		// Tolerate a vphoned that selected the flat shape despite the opt-in.
		return vphoneFlatTreeToNode(&tree), nil
	case tree.Format == "" && len(tree.Roots) > 0:
		return vphoneTreeToNode(&tree), nil
	case tree.Format == "" && tree.Elements != nil:
		// Older vphoned versions ignore nested=true and answer with a flat list.
		return vphoneFlatTreeToNode(&tree), nil
	default:
		return nil, fmt.Errorf("unsupported vphone ui.tree response (format %q); update vphoned", tree.Format)
	}
}

// vphoneElementProps maps the fields shared by nested and legacy flat elements.
func vphoneElementProps(element vphoneUITreeElement, tag string) map[string]string {
	props := map[string]string{
		"class": tag,
		"type":  tag,
	}
	addStringProp(props, "label", element.Label)
	addStringProp(props, "value", element.Value)
	addStringProp(props, "rawIdentifier", element.Identifier)
	if element.Enabled != nil {
		props["enabled"] = boolProp(*element.Enabled)
	}
	if element.Clickable {
		props["clickable"] = "true"
	}
	return props
}

// expandRootRectToChildren sets the synthetic root frame to the union of its
// children so the XML _size matches what the tree view draws.
func expandRootRectToChildren(root *core.Node) {
	for _, child := range root.Children {
		if child.Rect.X+child.Rect.Width > root.Rect.X+root.Rect.Width {
			root.Rect.Width = child.Rect.X + child.Rect.Width - root.Rect.X
		}
		if child.Rect.Y+child.Rect.Height > root.Rect.Y+root.Rect.Height {
			root.Rect.Height = child.Rect.Y + child.Rect.Height - root.Rect.Y
		}
	}
}

// vphoneFlatTreeToNode converts the legacy flat element list into a Node tree.
func vphoneFlatTreeToNode(tree *vphoneUITree) *core.Node {
	root := core.Node{
		ID:       "n-1",
		TagName:  core.DefaultRootTagName,
		Props:    map[string]string{"class": core.DefaultRootTagName},
		Children: []core.Node{},
	}
	if tree.Status != "" {
		root.Props["status"] = tree.Status
	}
	for i, element := range tree.Elements {
		if element.Frame == nil {
			continue
		}
		tag := element.Role
		if tag == "" {
			tag = "element"
		}
		root.Children = append(root.Children, core.Node{
			ID:      fmt.Sprintf("n-%d", i+2),
			TagName: tag,
			Rect: core.Rect{
				X:      int(element.Frame.X),
				Y:      int(element.Frame.Y),
				Width:  int(element.Frame.Width),
				Height: int(element.Frame.Height),
			},
			Props: vphoneElementProps(element, tag),
		})
	}
	expandRootRectToChildren(&root)
	return &root
}

// vphoneTreeToNode converts the nested accessibility tree into a Node tree.
// The vphoned roots are wrapped in a synthetic hierarchy root, mirroring
// parseDevicekitUI, and repeated ref nodes are kept as leaves so the tree
// stays finite.
func vphoneTreeToNode(tree *vphoneUITree) *core.Node {
	root := core.Node{
		ID:       "n-1",
		TagName:  core.DefaultRootTagName,
		Props:    map[string]string{"class": core.DefaultRootTagName},
		Children: []core.Node{},
	}
	if tree.Status != "" {
		root.Props["status"] = tree.Status
	}

	nextID := 1
	var convert func(element vphoneUITreeElement) core.Node
	convert = func(element vphoneUITreeElement) core.Node {
		nextID++
		id := fmt.Sprintf("n-%d", nextID)
		if element.Ref != "" {
			props := map[string]string{
				"class": "ref",
				"ref":   element.Ref,
			}
			if element.Cycle != nil {
				props["cycle"] = boolProp(*element.Cycle)
			}
			return core.Node{
				ID:      id,
				TagName: "ref",
				Props:   props,
			}
		}
		tag := element.Role
		if tag == "" {
			tag = "element"
		}
		props := vphoneElementProps(element, tag)
		if element.ParentVerified != nil {
			props["parentVerified"] = boolProp(*element.ParentVerified)
		}
		addStringProp(props, "childrenStatus", element.ChildrenStatus)
		node := core.Node{
			ID:       id,
			TagName:  tag,
			Props:    props,
			Children: []core.Node{},
		}
		if element.Frame != nil {
			node.Rect = core.Rect{
				X:      int(element.Frame.X),
				Y:      int(element.Frame.Y),
				Width:  int(element.Frame.Width),
				Height: int(element.Frame.Height),
			}
		}
		for _, child := range element.Children {
			node.Children = append(node.Children, convert(child))
		}
		return node
	}

	for _, element := range tree.Roots {
		root.Children = append(root.Children, convert(element))
	}
	expandRootRectToChildren(&root)
	return &root
}

// Wake wakes the display and passes the Lock Screen, entering the passcode
// when the guest has one.
func (c *VPhoneClient) Wake(ctx context.Context) error {
	return c.rpc(ctx, "screen.unlock", map[string]any{}, nil)
}

// vphoneAutoLockLease records how to undo a live-view Auto-Lock override.
// changed is false when the guest was already set to Never, so releasing the
// stream must not alter a setting the user configured themselves.
type vphoneAutoLockLease struct {
	changed bool
	seconds int
}

// DisableAutoLock turns off the guest's idle Auto-Lock and returns a lease that
// restores the previous timeout. Older vphoned versions without the
// display.auto_lock methods return an error so callers can keep their periodic
// wake check as a fallback.
func (c *VPhoneClient) DisableAutoLock(ctx context.Context) (vphoneAutoLockLease, error) {
	var state struct {
		Never   bool `json:"never"`
		Seconds int  `json:"seconds"`
	}
	if err := c.rpc(ctx, "display.auto_lock", map[string]any{}, &state); err != nil {
		return vphoneAutoLockLease{}, err
	}
	if state.Never {
		return vphoneAutoLockLease{}, nil
	}
	// Older vphoned replies may omit the current timeout; fall back to the
	// usual one-minute iOS Auto-Lock instead of leaving the device on Never.
	seconds := state.Seconds
	if seconds <= 0 {
		seconds = 60
	}
	if err := c.rpc(ctx, "display.auto_lock.set", map[string]any{"seconds": 0}, nil); err != nil {
		return vphoneAutoLockLease{}, err
	}
	return vphoneAutoLockLease{changed: true, seconds: seconds}, nil
}

// RestoreAutoLock puts the timeout remembered by DisableAutoLock back.
func (c *VPhoneClient) RestoreAutoLock(ctx context.Context, lease vphoneAutoLockLease) error {
	if !lease.changed {
		return nil
	}
	return c.rpc(ctx, "display.auto_lock.set", map[string]any{"seconds": lease.seconds}, nil)
}

// SetLocation simulates a GPS location through vphoned.
func (c *VPhoneClient) SetLocation(ctx context.Context, location core.DeviceLocation) error {
	params := map[string]any{
		"latitude":  location.Latitude,
		"longitude": location.Longitude,
	}
	if location.Altitude != nil {
		params["altitude"] = *location.Altitude
	}
	return c.rpc(ctx, "location.set", params, nil)
}

// ClearLocation stops simulating the location through vphoned.
func (c *VPhoneClient) ClearLocation(ctx context.Context) error {
	return c.rpc(ctx, "location.clear", map[string]any{}, nil)
}

// Clipboard reads the guest clipboard text. vphoned reports images separately;
// image support is added when the API grows a way to pull them.
func (c *VPhoneClient) Clipboard(ctx context.Context) (string, error) {
	var result struct {
		Text string `json:"text"`
	}
	if err := c.rpc(ctx, "clipboard.get", map[string]any{}, &result); err != nil {
		return "", err
	}
	return result.Text, nil
}

// SetClipboard replaces the guest clipboard text.
func (c *VPhoneClient) SetClipboard(ctx context.Context, text string) error {
	return c.rpc(ctx, "clipboard.set", map[string]any{"text": text}, nil)
}

// vphoneApp is one entry of the apps.list reply; only the bundle id is needed
// by uiautodev today.
type vphoneApp struct {
	BundleID string `json:"bundle_id"`
}

// ListApps returns the installed apps. The scope filter maps onto vphoned's
// own filter values.
func (c *VPhoneClient) ListApps(ctx context.Context, scope core.AppScope) ([]vphoneApp, error) {
	var filter string
	switch scope {
	case core.AppScopeUser:
		filter = "user"
	case core.AppScopeSystem:
		filter = "system"
	case core.AppScopeAll:
		filter = "all"
	default:
		return nil, fmt.Errorf("invalid app scope: %s", scope)
	}
	apps := []vphoneApp{}
	cursor := ""
	for {
		params := map[string]any{"filter": filter, "limit": 1000}
		if cursor != "" {
			params["cursor"] = cursor
		}
		var result struct {
			Apps       []vphoneApp `json:"apps"`
			NextCursor string      `json:"next_cursor"`
		}
		if err := c.rpc(ctx, "apps.list", params, &result); err != nil {
			return nil, err
		}
		apps = append(apps, result.Apps...)
		if result.NextCursor == "" {
			break
		}
		cursor = result.NextCursor
	}
	return apps, nil
}

// LaunchApp launches an app by bundle id.
func (c *VPhoneClient) LaunchApp(ctx context.Context, bundleID string) error {
	return c.rpc(ctx, "apps.launch", map[string]any{"bundle_id": bundleID}, nil)
}

// OpenURL opens a URL in the guest's default handler through vphoned.
func (c *VPhoneClient) OpenURL(ctx context.Context, rawURL string) error {
	return c.rpc(ctx, "apps.open_url", map[string]any{"url": rawURL}, nil)
}

// TerminateApp stops an app by bundle id.
func (c *VPhoneClient) TerminateApp(ctx context.Context, bundleID string) error {
	return c.rpc(ctx, "apps.terminate", map[string]any{"bundle_id": bundleID}, nil)
}

// UninstallApp uninstalls an app by bundle id.
func (c *VPhoneClient) UninstallApp(ctx context.Context, bundleID string) error {
	return c.rpc(ctx, "apps.uninstall", map[string]any{"bundle_id": bundleID, "force": true}, nil)
}

// ForegroundApp returns the frontmost app.
func (c *VPhoneClient) ForegroundApp(ctx context.Context) (vphoneApp, error) {
	var app vphoneApp
	err := c.rpc(ctx, "apps.foreground", map[string]any{}, &app)
	return app, err
}

// InstallApp streams an IPA into the guest and asks vphoned to install it.
// vphoned signs and registers the app and deletes the staging file afterwards.
func (c *VPhoneClient) InstallApp(ctx context.Context, localPath string) error {
	return c.InstallAppWithProgress(ctx, localPath, nil)
}

// InstallAppWithProgress streams an IPA into the guest and asks vphoned to
// install it. When a progress callback is set and the vphone-vm host API is
// reachable, the upload goes through its file route so byte progress is
// reported as the package is sent; otherwise it falls back to the machine
// socket push verb and reports completion once the whole file is in the guest.
func (c *VPhoneClient) InstallAppWithProgress(ctx context.Context, localPath string, onProgress func(sent, total int64)) error {
	info, err := os.Stat(localPath)
	if err != nil {
		return errors.Wrap(err, "stat IPA")
	}
	guestPath := fmt.Sprintf("/tmp/uiautodev-%d.ipa", time.Now().UnixNano())
	uploaded := false
	if onProgress != nil {
		err := vphoneUploadViaHostAPI(ctx, c.udid, localPath, guestPath, info.Size(), onProgress)
		if err == nil {
			uploaded = true
		} else if !errors.Is(err, errVPhoneHostAPIUnavailable) {
			return errors.Wrap(err, "upload IPA")
		}
	}
	if !uploaded {
		if err := c.call(ctx, vphonePushRequest{T: "push", Local: localPath, Path: guestPath}, nil); err != nil {
			return errors.Wrap(err, "upload IPA")
		}
		if onProgress != nil {
			onProgress(info.Size(), info.Size())
		}
	}
	return c.rpc(ctx, "apps.install", map[string]any{"path": guestPath}, nil)
}

// vphoneExecTimeout bounds CLI runs such as the machine list.
const vphoneExecTimeout = 30 * time.Second

// execVPhoneCLI runs a vphone-cli subcommand and returns stdout. Shared by the
// package helpers that need the CLI outside the machine-socket path.
func execVPhoneCLI(ctx context.Context, args ...string) (string, error) {
	cli := VPhoneCLIPath()
	if cli == "" {
		return "", errors.New("vphone-launchpad is not installed")
	}
	if _, ok := ctx.Deadline(); !ok {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, vphoneExecTimeout)
		defer cancel()
	}
	cmd := executil.NewCommandContext(ctx, cli, args...)
	var stdout, stderr strings.Builder
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		return "", fmt.Errorf("vphone-cli %s: %w: %s", strings.Join(args, " "), err, strings.TrimSpace(stderr.String()))
	}
	return stdout.String(), nil
}

// vphoneMachineFromList resolves one machine from the (cached) machine list.
func vphoneMachineFromList(ctx context.Context, udid string) (*VPhoneMachine, error) {
	machines, err := listVPhoneMachinesCached(ctx)
	if err != nil {
		return nil, err
	}
	for i := range machines {
		if machines[i].UDID == udid {
			return &machines[i], nil
		}
	}
	return nil, fmt.Errorf("no vphone machine with UDID %s", udid)
}
