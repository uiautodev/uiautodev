package android

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"image"
	"io"
	"log/slog"
	"net"
	"net/http"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/codeskyblue/go-adbkit/adb"
	"github.com/codeskyblue/go-adbkit/tcpusb"
	"github.com/pkg/errors"
	"github.com/uiautodev/uiautodev/webserver/device/internal/core"
	"github.com/uiautodev/uiautodev/webserver/utils"
)

// getAdbClient builds a client per call so a helper that was resolved from the
// PATH fallback is replaced once its download succeeds; the client only holds
// options, so there is nothing expensive to reuse.
func getAdbClient() *adb.Client {
	return adb.NewClientWithOptions(adb.ClientOptions{
		Bin: AdbPath(),
	})
}

// hideRemoteAndroid hides Android devices connected over the network
// (adb connect ip:port). They are listed by default.
var hideRemoteAndroid atomic.Bool

// SetHideRemoteAndroid configures whether network Android devices are hidden.
func SetHideRemoteAndroid(hide bool) {
	hideRemoteAndroid.Store(hide)
}

// RemoteAndroidHidden reports whether network Android devices are hidden.
func RemoteAndroidHidden() bool {
	return hideRemoteAndroid.Load()
}

// IsNetworkAndroidSerial reports whether an adb serial is a host:port endpoint
// created by `adb connect` (an IP address or hostname), as opposed to a USB or
// emulator serial.
func IsNetworkAndroidSerial(serial string) bool {
	host, port, err := net.SplitHostPort(serial)
	if err != nil {
		return false
	}
	if host == "" {
		return false
	}
	p, err := strconv.Atoi(port)
	return err == nil && p > 0 && p <= 65535
}

// filterAndroidSerials removes network serials when hideRemote is set.
func filterAndroidSerials(serials []string, hideRemote bool) []string {
	if !hideRemote {
		return serials
	}
	filtered := make([]string, 0, len(serials))
	for _, serial := range serials {
		if IsNetworkAndroidSerial(serial) {
			continue
		}
		filtered = append(filtered, serial)
	}
	return filtered
}

// AndroidDeviceManager implements DeviceEnumerator for Android devices
type AndroidDeviceManager struct{}

// ListSerials returns a list of Android device serial numbers. Network devices
// (ip:port) are skipped when SetHideRemoteAndroid(true) was called.
func (e *AndroidDeviceManager) ListSerials() ([]string, error) {
	client := getAdbClient()
	infos, err := client.ListDevices()
	if err != nil {
		return nil, err
	}
	var serials []string
	for _, info := range infos {
		if info.State != "device" {
			continue
		}
		serials = append(serials, info.Serial)
	}
	return filterAndroidSerials(serials, RemoteAndroidHidden()), nil
}

// AndroidDevice implements Android-specific device operations.
type AndroidDevice struct {
	serial string

	// adbkitMu guards the forwarding server fields: the cache may release and
	// re-acquire the same device from different goroutines.
	adbkitMu     sync.Mutex
	adbkitServer *tcpusb.Server
	adbkitPort   int // Track the port used for adbkit

	// shellRunner and file helpers are test seams; nil uses adbkit directly.
	shellRunner   func(command string, timeoutMs int64) (string, error)
	shellStreamFn func(ctx context.Context, command string) (net.Conn, error)
	syncConnFn    func(ctx context.Context) (net.Conn, error)
	fileSizeFn    func(path string) (uint32, error)
	pushFileFn    func(path string, data []byte, mode uint32) error
	readFileFn    func(path string) ([]byte, error)
}

func NewAndroidDevice(serial string) *AndroidDevice {
	// If the serial contains ":", it may be a network device, ensure connected
	if strings.Contains(serial, ":") {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		getAdbClient().ConnectContext(ctx, serial)
	}
	return &AndroidDevice{
		serial: serial,
	}
}

func (d *AndroidDevice) getAdbkitDevice() *adb.Device {
	client := getAdbClient()
	return client.Device(adb.DeviceWithSerial(d.serial))
}

func (d *AndroidDevice) Info() core.DeviceInfo {
	device := d.getAdbkitDevice()
	props, err := device.Properties()
	if err != nil {
		return core.DeviceInfo{}
	}

	state, _ := device.State()
	propsMap := androidInfoProps(d.serial, props, state)
	disabled := state != "device" && state != "online"
	kind := androidDeviceKind(d.serial, props)
	return core.DeviceInfo{
		Platform:   "android",
		DeviceType: kind,
		ID:         "a-" + d.serial,
		Props:      propsMap,
		Disabled:   disabled,
	}
}

// androidInfoProps is the API-facing subset of the device properties. It is
// separate from Info so the mapping can be tested without a live device.
func androidInfoProps(serial string, props map[string]string, state string) map[string]interface{} {
	return map[string]interface{}{
		"serial":     serial,
		"product":    props["ro.product.name"],
		"model":      props["ro.product.model"],
		"state":      state,
		"emulator":   isAndroidEmulatorSerial(serial),
		"os_version": androidOSVersion(props),
	}
}

// androidOSVersion returns the Android release version, falling back to the
// SDK level when the release property is missing.
func androidOSVersion(props map[string]string) string {
	if release := strings.TrimSpace(props["ro.build.version.release"]); release != "" {
		return release
	}
	return strings.TrimSpace(props["ro.build.version.sdk"])
}

// RunShell runs adb shell <cmd> with optional timeout in milliseconds.
// Returns combined stdout/stderr and error.
func (d *AndroidDevice) RunShell(cmdStr string, timeoutMs int64) (string, error) {
	return d.RunShellContext(context.Background(), cmdStr, timeoutMs)
}

// RunShellContext runs adb shell <cmd> bounded by both ctx and timeoutMs.
// Returns combined stdout/stderr and error.
func (d *AndroidDevice) RunShellContext(ctx context.Context, cmdStr string, timeoutMs int64) (string, error) {
	slog.Debug("running adb shell command", "serial", d.serial, "cmd", cmdStr, "timeoutMs", timeoutMs)
	if ctx == nil {
		ctx = context.Background()
	}
	device := d.getAdbkitDevice()

	if timeoutMs > 0 {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, time.Duration(timeoutMs)*time.Millisecond)
		defer cancel()
	}

	output, err := device.RunCommandContext(ctx, cmdStr)
	if err != nil {
		if ctx.Err() != nil {
			return "", ctx.Err()
		}
		return "", err
	}

	return output, nil
}

// GetOrientation returns the device orientation using `dumpsys input`.
// Returns 0 for portrait, 1 for landscape.
func (d *AndroidDevice) GetOrientation() (int, error) {
	return d.GetOrientationContext(context.Background())
}

// GetOrientationContext is GetOrientation bounded by ctx.
func (d *AndroidDevice) GetOrientationContext(ctx context.Context) (int, error) {
	out, err := d.runShellContext(ctx, "dumpsys input", 5000)
	if err != nil {
		return 0, err
	}
	// Parse output for surfaceOrientation
	// Example lines: "SurfaceOrientation: 1" or "mSurfaceOrientation=1"
	outStr := string(out)
	re := regexp.MustCompile(`(?:SurfaceOrientation|mSurfaceOrientation)[\s:=]+(\d+)`)
	matches := re.FindStringSubmatch(outStr)
	if len(matches) >= 2 {
		orientation, err := strconv.Atoi(matches[1])
		if err != nil {
			return 0, err
		}
		return orientation, nil
	}
	return 0, nil
}

// GetScreenSize returns device physical width and height using `wm size`.
// Automatically adjusts width and height based on device orientation.
func (d *AndroidDevice) GetScreenSize() (int, int, error) {
	return d.GetScreenSizeContext(context.Background())
}

// GetScreenSizeContext is GetScreenSize bounded by ctx.
func (d *AndroidDevice) GetScreenSizeContext(ctx context.Context) (int, int, error) {
	out, err := d.runShellContext(ctx, "wm size", 5000)
	if err != nil {
		return 0, 0, err
	}
	outStr := strings.TrimSpace(string(out))
	if strings.Contains(outStr, ":") {
		parts := strings.SplitN(outStr, ":", 2)
		outStr = strings.TrimSpace(parts[1])
	}
	dims := strings.SplitN(outStr, "x", 2)
	if len(dims) != 2 {
		return 0, 0, fmt.Errorf("unexpected wm size output: %s", outStr)
	}
	w, err := strconv.Atoi(strings.TrimSpace(dims[0]))
	if err != nil {
		return 0, 0, err
	}
	h, err := strconv.Atoi(strings.TrimSpace(dims[1]))
	if err != nil {
		return 0, 0, err
	}

	// Check orientation and swap if landscape (rotation 90 or 270 degrees)
	orientation, err := d.GetOrientationContext(ctx)
	if err == nil && (orientation == 1 || orientation == 3) {
		// Landscape: swap width and height
		return h, w, nil
	}
	return w, h, nil
}

// Tap executes input tap x y on device.
func (d *AndroidDevice) Tap(x, y int) error {
	return d.TapContext(context.Background(), x, y)
}

// TapContext executes input tap x y bounded by ctx.
func (d *AndroidDevice) TapContext(ctx context.Context, x, y int) error {
	cmdStr := fmt.Sprintf("input tap %d %d", x, y)
	_, err := d.runShellContext(ctx, cmdStr, 3000)
	return err
}

const androidScreencapTimeout = 10 * time.Second

func (d *AndroidDevice) Screenshot() (image.Image, error) {
	return d.ScreenshotContext(context.Background())
}

// ScreenshotContext captures the screen bounded by ctx, falling back to yadb.
func (d *AndroidDevice) ScreenshotContext(ctx context.Context) (image.Image, error) {
	img, err := d.screencapWithTimeoutContext(ctx, androidScreencapTimeout)
	if err == nil {
		return img, nil
	}
	if ctxErr := ctx.Err(); ctxErr != nil {
		return nil, ctxErr
	}
	slog.Warn("screencap failed, falling back to yadb", "serial", d.serial, "error", err)
	img, yadbErr := d.screenshotByYadbContext(ctx)
	if yadbErr != nil {
		return nil, fmt.Errorf("screencap failed: %v; yadb fallback failed: %w", err, yadbErr)
	}
	return img, nil
}

// openShellContext opens a streaming shell connection bounded by ctx.
func (d *AndroidDevice) openShellContext(ctx context.Context, command string) (net.Conn, error) {
	if d.shellStreamFn != nil {
		return d.shellStreamFn(ctx, command)
	}
	return d.getAdbkitDevice().ShellContext(ctx, command)
}

func (d *AndroidDevice) screencapWithTimeout(timeout time.Duration) (image.Image, error) {
	return d.screencapWithTimeoutContext(context.Background(), timeout)
}

func (d *AndroidDevice) screencapWithTimeoutContext(ctx context.Context, timeout time.Duration) (image.Image, error) {
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	conn, err := d.openShellContext(ctx, "screencap -p")
	if err != nil {
		if timeoutErr := screencapTimeoutError(ctx, err, timeout); timeoutErr != nil {
			return nil, timeoutErr
		}
		return nil, err
	}
	defer conn.Close()

	// adbkit binds ctx to the shell connection: the deadline is applied to the
	// connection and cancellation closes it, so ReadAll returns on timeout.
	data, err := io.ReadAll(conn)
	if err != nil {
		if timeoutErr := screencapTimeoutError(ctx, err, timeout); timeoutErr != nil {
			return nil, timeoutErr
		}
		return nil, fmt.Errorf("failed to read screencap data: %w", err)
	}
	img, _, err := image.Decode(bytes.NewReader(data))
	if err != nil {
		return nil, fmt.Errorf("failed to decode screencap image: %w", err)
	}
	return img, nil
}

// screencapTimeoutError maps a context timeout or canceled context to a
// screencap error. It returns nil when err is unrelated to ctx.
func screencapTimeoutError(ctx context.Context, err error, timeout time.Duration) error {
	var netErr net.Error
	if err != nil && errors.As(err, &netErr) && netErr.Timeout() {
		return fmt.Errorf("screencap timed out after %s", timeout)
	}
	if ctxErr := ctx.Err(); ctxErr != nil {
		if errors.Is(ctxErr, context.DeadlineExceeded) {
			return fmt.Errorf("screencap timed out after %s", timeout)
		}
		return ctxErr
	}
	if deadline, ok := ctx.Deadline(); ok && !time.Now().Before(deadline) {
		return fmt.Errorf("screencap timed out after %s", timeout)
	}
	return nil
}

// GetScreens retrieves all display/screen information from the device
func (d *AndroidDevice) GetScreens() ([]core.Screen, error) {
	// Use SurfaceFlinger to list display IDs
	output, err := d.RunShell("dumpsys SurfaceFlinger --display-id", 5000)
	if err != nil {
		// Fallback to a default screen
		screens := []core.Screen{{ID: "0"}}
		return screens, nil
	}

	// Parse output for display id patterns. Examples of lines we expect:
	//   Display 0
	//   displayId=0
	// Use regexes to cover common variants.
	reDisplay := regexp.MustCompile(`Display\s*#?\s*(\d+)`)
	reId := regexp.MustCompile(`displayId[:=]?\s*(\d+)`)

	lines := strings.Split(output, "\n")
	screens := make([]core.Screen, 0)
	seen := make(map[string]bool)

	for _, line := range lines {
		line = strings.TrimSpace(line)
		if m := reDisplay.FindStringSubmatch(line); len(m) > 1 {
			id := m[1]
			if !seen[id] {
				screens = append(screens, core.Screen{ID: id})
				seen[id] = true
			}
			continue
		}
		if m := reId.FindStringSubmatch(line); len(m) > 1 {
			id := m[1]
			if !seen[id] {
				screens = append(screens, core.Screen{ID: id})
				seen[id] = true
			}
			continue
		}
	}

	// If none found, try to extract any solitary small integers on lines containing 'Display' or 'display'
	if len(screens) == 0 {
		reAnyNum := regexp.MustCompile(`(\d+)`)
		for _, line := range lines {
			lower := strings.ToLower(line)
			if strings.Contains(lower, "display") {
				if m := reAnyNum.FindStringSubmatch(line); len(m) > 1 {
					id := m[1]
					if !seen[id] {
						screens = append(screens, core.Screen{ID: id})
						seen[id] = true
					}
				}
			}
		}
	}

	// Final fallback to single display id 0
	if len(screens) == 0 {
		screens = []core.Screen{{ID: "0"}}
	}

	return screens, nil
}

func (d *AndroidDevice) GetUITree() (*core.Node, error) {
	return d.GetUITreeContext(context.Background())
}

// GetUITreeContext dumps the UI hierarchy bounded by ctx.
func (d *AndroidDevice) GetUITreeContext(ctx context.Context) (*core.Node, error) {
	return d.GetUITreeWithBackendContext(ctx, "")
}

// GetUITreeWithBackend dumps the UI hierarchy using the requested backend.
//
// With no backend the persistent accessibility helper is tried first because
// it returns every window without paying JVM startup; then yadb's fast
// single-window layout dump, then a plain uiautomator dump. The explicit yadb
// backend keeps the fast path only. Every path falls back to uiautomator2 as a
// last resort.
func (d *AndroidDevice) GetUITreeWithBackend(backend core.UITreeBackend) (*core.Node, error) {
	return d.GetUITreeWithBackendContext(context.Background(), backend)
}

// GetUITreeWithBackendContext is GetUITreeWithBackend bounded by ctx.
func (d *AndroidDevice) GetUITreeWithBackendContext(ctx context.Context, backend core.UITreeBackend) (*core.Node, error) {
	xmlContent, err := d.dumpPageXMLByBackendContext(ctx, backend)
	if err != nil {
		return nil, err
	}
	return d.buildUITreeContext(ctx, xmlContent)
}

// dumpPageXMLByBackend binds the Android backend chain to this device.
func (d *AndroidDevice) dumpPageXMLByBackend(backend core.UITreeBackend) ([]byte, error) {
	return d.dumpPageXMLByBackendContext(context.Background(), backend)
}

func (d *AndroidDevice) dumpPageXMLByBackendContext(ctx context.Context, backend core.UITreeBackend) ([]byte, error) {
	return dumpPageXMLByBackendContext(
		ctx,
		backend,
		d.getPageXMLByA11yContext,
		d.getPageXMLByYadbContext,
		d.getPageXMLByCmdContext,
		d.getPageXMLByU2Context,
	)
}

// buildUITree parses raw uiautomator XML and fills in the screen size when the
// XML does not carry it.
func (d *AndroidDevice) buildUITree(xmlContent []byte) (*core.Node, error) {
	return d.buildUITreeContext(context.Background(), xmlContent)
}

func (d *AndroidDevice) buildUITreeContext(ctx context.Context, xmlContent []byte) (*core.Node, error) {
	root, err := core.ParseUIXML(string(xmlContent))
	if err != nil {
		return nil, err
	}
	// If width/height not present in XML, populate from wm size
	if root.Rect.Width == 0 || root.Rect.Height == 0 {
		w, h, err := d.GetScreenSizeContext(ctx)
		slog.Debug("fetched screen size for ui tree", "width", w, "height", h)
		if err == nil {
			root.Rect.Width = w
			root.Rect.Height = h
		}
	}
	return root, nil
}

func (d *AndroidDevice) getPageXMLByU2() ([]byte, error) {
	return d.getPageXMLByU2Context(context.Background())
}

func (d *AndroidDevice) getPageXMLByU2Context(ctx context.Context) ([]byte, error) {
	// Use uiautomator2 to get the UI hierarchy XML
	device := d.getAdbkitDevice()
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()

	conn, err := device.OpenSocketContext(ctx, "tcp:9008")
	if err != nil {
		return nil, errors.Wrap(err, "failed to open uiautomator2 socket")
	}
	defer conn.Close()

	// Build JSON-RPC request body
	reqBody := `{"jsonrpc": "2.0", "id": 1, "method": "dumpWindowHierarchy", "params": [false, 50]}`
	req, err := http.NewRequestWithContext(ctx, "POST", "http://localhost/jsonrpc/0", strings.NewReader(reqBody))
	if err != nil {
		return nil, errors.Wrap(err, "failed to create HTTP request")
	}
	req.Header.Set("Content-Type", "application/json")

	// Write the request to the connection
	if err := req.Write(conn); err != nil {
		return nil, errors.Wrap(err, "failed to write HTTP request")
	}

	// Read the response from the connection
	resp, err := http.ReadResponse(bufio.NewReader(conn), req)
	if err != nil {
		return nil, errors.Wrap(err, "failed to read HTTP response")
	}
	defer resp.Body.Close()

	// Parse JSON-RPC response
	var respBody struct {
		JSONRPC string `json:"jsonrpc"`
		ID      int    `json:"id"`
		Result  string `json:"result"`
		Error   *struct {
			Code    int    `json:"code"`
			Message string `json:"message"`
		} `json:"error"`
	}

	if err := json.NewDecoder(resp.Body).Decode(&respBody); err != nil {
		return nil, errors.Wrap(err, "failed to parse uiautomator2 JSON response")
	}

	if respBody.Error != nil {
		return nil, fmt.Errorf("uiautomator2 error: %s", respBody.Error.Message)
	}

	return []byte(respBody.Result), nil
}

// dumpUITreeXML runs a uiautomator dump command and reads the resulting file.
func (d *AndroidDevice) dumpUITreeXML(cmd string) ([]byte, error) {
	return d.dumpUITreeXMLContext(context.Background(), cmd)
}

func (d *AndroidDevice) dumpUITreeXMLContext(ctx context.Context, cmd string) ([]byte, error) {
	output, err := d.runShellContext(ctx, cmd, 15000)
	if err != nil {
		return nil, errors.Wrap(err, "failed to run uiautomator dump")
	}
	if !strings.Contains(output, "UI hierchary dumped to:") {
		return nil, fmt.Errorf("uiautomator dump failed: %s", output)
	}
	dumpContent, err := d.readFileContext(ctx, "/sdcard/window_dump.xml")
	if err != nil {
		return nil, errors.Wrap(err, "failed to open UI dump file")
	}
	return []byte(dumpContent), nil
}

// getPageXMLByWindows dumps every window on the main display with
// `uiautomator dump --windows` (Android 12+). The output root is <displays>
// and is understood by ParseUIXML.
func (d *AndroidDevice) getPageXMLByWindows() ([]byte, error) {
	return d.getPageXMLByWindowsContext(context.Background())
}

func (d *AndroidDevice) getPageXMLByWindowsContext(ctx context.Context) ([]byte, error) {
	return d.dumpUITreeXMLContext(ctx, "uiautomator dump --windows /sdcard/window_dump.xml")
}

// getPageXMLByPlainCmd dumps only the focused window. It is used on Android 11
// and older, where --windows is not supported.
func (d *AndroidDevice) getPageXMLByPlainCmd() ([]byte, error) {
	return d.getPageXMLByPlainCmdContext(context.Background())
}

func (d *AndroidDevice) getPageXMLByPlainCmdContext(ctx context.Context) ([]byte, error) {
	return d.dumpUITreeXMLContext(ctx, "uiautomator dump /sdcard/window_dump.xml")
}

// getPageXMLByCmd retrieves the UI hierarchy for the main screen using
// uiautomator dump, preferring the multi-window form and falling back to the
// plain single-window dump on older Android versions.
func (d *AndroidDevice) getPageXMLByCmd() ([]byte, error) {
	return d.getPageXMLByCmdContext(context.Background())
}

func (d *AndroidDevice) getPageXMLByCmdContext(ctx context.Context) ([]byte, error) {
	xmlContent, err := d.getPageXMLByWindowsContext(ctx)
	if err == nil {
		return xmlContent, nil
	}
	if ctxErr := ctx.Err(); ctxErr != nil {
		return nil, ctxErr
	}
	slog.Warn("uiautomator --windows dump failed, falling back to single-window dump", "error", err)
	return d.getPageXMLByPlainCmdContext(ctx)
}

func (d *AndroidDevice) LongPress(x, y, durationMs int) error {
	return d.LongPressContext(context.Background(), x, y, durationMs)
}

// LongPressContext holds a finger at (x, y) for durationMs via input swipe,
// which keeps the pointer down for the full duration even when start and end
// match. Android treats the held pointer as a long press.
func (d *AndroidDevice) LongPressContext(ctx context.Context, x, y, durationMs int) error {
	if durationMs <= 0 {
		durationMs = 1000
	}
	cmdStr := fmt.Sprintf("input swipe %d %d %d %d %d", x, y, x, y, durationMs)
	_, err := d.runShellContext(ctx, cmdStr, int64(durationMs)+5000)
	return err
}

func (d *AndroidDevice) Swipe(x1, y1, x2, y2, durationMs int) error {
	return d.SwipeContext(context.Background(), x1, y1, x2, y2, durationMs)
}

// SwipeContext simulates a swipe bounded by ctx.
func (d *AndroidDevice) SwipeContext(ctx context.Context, x1, y1, x2, y2, durationMs int) error {
	cmdStr := fmt.Sprintf("input swipe %d %d %d %d %d", x1, y1, x2, y2, durationMs)
	_, err := d.runShellContext(ctx, cmdStr, 5000)
	return err
}

func (d *AndroidDevice) InputText(text string) error {
	return d.InputTextContext(context.Background(), text)
}

// InputTextContext sends text to the device bounded by ctx.
func (d *AndroidDevice) InputTextContext(ctx context.Context, text string) error {
	// yadb pastes via clipboard, supporting non-ASCII text such as Chinese.
	if err := d.inputTextByYadbContext(ctx, text); err == nil {
		return nil
	} else {
		if ctxErr := ctx.Err(); ctxErr != nil {
			return ctxErr
		}
		slog.Warn("yadb input text failed, falling back to input text", "serial", d.serial, "error", err)
	}
	// Fallback to native input text, escape spaces.
	escapedText := strings.ReplaceAll(text, " ", "%s")
	cmdStr := fmt.Sprintf("input text %s", escapedText)
	_, err := d.runShellContext(ctx, cmdStr, 5000)
	return err
}

// ClearText selects all text in the currently focused field and deletes it.
// Uses yadb first, and falls back to the native method which requires
// Android 12+ (SDK 31) for the Shift+Move_Home combination.
func (d *AndroidDevice) ClearText() error {
	return d.ClearTextContext(context.Background())
}

// ClearTextContext selects all text in the currently focused field and deletes
// it, bounded by ctx.
func (d *AndroidDevice) ClearTextContext(ctx context.Context) error {
	if err := d.clearTextByYadbContext(ctx); err == nil {
		return nil
	} else {
		if ctxErr := ctx.Err(); ctxErr != nil {
			return ctxErr
		}
		slog.Warn("yadb clear text failed, falling back to native method", "serial", d.serial, "error", err)
	}
	sdk, err := d.sdkVersionContext(ctx)
	if err != nil {
		return errors.Wrap(err, "ClearText: failed to read sdk version")
	}
	if sdk < 31 {
		return fmt.Errorf("ClearText is not supported on Android %d (SDK %d), requires SDK >= 31", sdk-1, sdk)
	}
	commands := []string{
		"input keyevent KEYCODE_MOVE_END",
		"input keycombination KEYCODE_SHIFT_LEFT KEYCODE_MOVE_HOME",
		"input keyevent KEYCODE_DEL",
	}
	for _, cmd := range commands {
		if _, err := d.runShellContext(ctx, cmd, 5000); err != nil {
			return errors.Wrap(err, "ClearText failed")
		}
	}
	return nil
}

// sdkVersion returns the Android SDK level (e.g. 31 for Android 12) via
// `getprop ro.build.version.sdk`.
func (d *AndroidDevice) sdkVersion() (int, error) {
	return d.sdkVersionContext(context.Background())
}

func (d *AndroidDevice) sdkVersionContext(ctx context.Context) (int, error) {
	out, err := d.runShellContext(ctx, "getprop ro.build.version.sdk", 5000)
	if err != nil {
		return 0, err
	}
	sdk, err := strconv.Atoi(strings.TrimSpace(out))
	if err != nil {
		return 0, fmt.Errorf("invalid sdk version %q: %w", strings.TrimSpace(out), err)
	}
	return sdk, nil
}

// PressKey simulates a key event on the device. metaState is currently
// ignored and only the single key is pressed.
func (d *AndroidDevice) PressKey(keyName core.KeyName, metaState core.MetaState) error {
	return d.PressKeyContext(context.Background(), keyName, metaState)
}

// PressKeyContext simulates a key event bounded by ctx.
func (d *AndroidDevice) PressKeyContext(ctx context.Context, keyName core.KeyName, metaState core.MetaState) error {
	androidKeyCode, ok := androidKeyName(keyName)
	if !ok {
		return fmt.Errorf("unsupported key name: %s", keyName)
	}

	cmdStr := fmt.Sprintf("input keyevent %s", androidKeyCode)
	_, err := d.runShellContext(ctx, cmdStr, 3000)
	return err
}

// androidKeyName maps a logical key name to the Android keycode name.
func androidKeyName(keyName core.KeyName) (string, bool) {
	switch keyName {
	case core.KeyHome:
		return "KEYCODE_HOME", true
	case core.KeyBack:
		return "KEYCODE_BACK", true
	case core.KeyMenu:
		return "KEYCODE_MENU", true
	case core.KeyRecents:
		return "KEYCODE_APP_SWITCH", true
	case core.KeyPower:
		return "KEYCODE_POWER", true
	case core.KeyVolumeUp:
		return "KEYCODE_VOLUME_UP", true
	case core.KeyVolumeDown:
		return "KEYCODE_VOLUME_DOWN", true
	case core.KeyTab:
		return "KEYCODE_TAB", true
	case core.KeySpace:
		return "KEYCODE_SPACE", true
	case core.KeyEnter:
		return "KEYCODE_ENTER", true
	case core.KeyEscape:
		return "KEYCODE_ESCAPE", true
	case core.KeyBackspace:
		return "KEYCODE_DEL", true
	case core.KeyDelete:
		return "KEYCODE_FORWARD_DEL", true
	case core.KeyCapsLock:
		return "KEYCODE_CAPS_LOCK", true
	case core.KeyPageUp:
		return "KEYCODE_PAGE_UP", true
	case core.KeyPageDown:
		return "KEYCODE_PAGE_DOWN", true
	case core.KeyInsert:
		return "KEYCODE_INSERT", true
	case core.KeyDpadUp:
		return "KEYCODE_DPAD_UP", true
	case core.KeyDpadDown:
		return "KEYCODE_DPAD_DOWN", true
	case core.KeyDpadLeft:
		return "KEYCODE_DPAD_LEFT", true
	case core.KeyDpadRight:
		return "KEYCODE_DPAD_RIGHT", true
	case core.KeyDpadCenter:
		return "KEYCODE_DPAD_CENTER", true
	case core.KeyComma:
		return "KEYCODE_COMMA", true
	case core.KeyPeriod:
		return "KEYCODE_PERIOD", true
	case core.KeyMinus:
		return "KEYCODE_MINUS", true
	case core.KeyEquals:
		return "KEYCODE_EQUALS", true
	case core.KeySemicolon:
		return "KEYCODE_SEMICOLON", true
	case core.KeyQuote:
		return "KEYCODE_APOSTROPHE", true
	case core.KeySlash:
		return "KEYCODE_SLASH", true
	case core.KeyBackslash:
		return "KEYCODE_BACKSLASH", true
	case core.KeyLeftBracket:
		return "KEYCODE_LEFT_BRACKET", true
	case core.KeyRightBracket:
		return "KEYCODE_RIGHT_BRACKET", true
	case core.KeyBackquote:
		return "KEYCODE_GRAVE", true
	case core.KeyPlus:
		return "KEYCODE_PLUS", true
	case core.KeyAt:
		return "KEYCODE_AT", true
	}
	// Single character keys: a-z and 0-9
	if len(keyName) == 1 {
		c := keyName[0]
		if c >= 'a' && c <= 'z' {
			return "KEYCODE_" + strings.ToUpper(string(c)), true
		}
		if c >= '0' && c <= '9' {
			return "KEYCODE_" + string(c), true
		}
	}
	return "", false
}

func (d *AndroidDevice) AcquireDeviceConnect() (*core.DeviceConnectInfo, error) {
	d.adbkitMu.Lock()
	defer d.adbkitMu.Unlock()
	return d.acquireDeviceConnectLocked()
}

// acquireDeviceConnectLocked starts the tcpusb bridge once per device. Caller
// holds adbkitMu so a concurrent release cannot close the new port.
func (d *AndroidDevice) acquireDeviceConnectLocked() (*core.DeviceConnectInfo, error) {
	if d.adbkitServer != nil {
		slog.Debug("adbkit server already running", "serial", d.serial, "port", d.adbkitPort)
		return d.genDeviceConnectInfoLocked(), nil
	}

	// Get a free port for the adbkit server
	port, err := utils.GetFreePort()
	if err != nil {
		return nil, errors.Wrap(err, "failed to get free port")
	}
	slog.Debug("free port for adbkit", "serial", d.serial, "port", port)

	bridge := tcpusb.NewBridge(d.serial)
	bridge.Config.Port = port
	server, err := bridge.StartWithServer()
	if err != nil {
		return nil, errors.Wrap(err, "failed to start adbkit tcpusb bridge")
	}
	d.adbkitServer = server
	d.adbkitPort = port
	slog.Info("acquired adb bridge", "serial", d.serial, "port", port)
	return d.genDeviceConnectInfoLocked(), nil
}

// genDeviceConnectInfoLocked reads the port. Caller holds adbkitMu.
func (d *AndroidDevice) genDeviceConnectInfoLocked() *core.DeviceConnectInfo {
	return &core.DeviceConnectInfo{
		Type:      "tcp",
		Transport: "adb",
		Endpoint:  fmt.Sprintf("localhost:%d", d.adbkitPort),
	}
}

func (d *AndroidDevice) ReleaseDeviceConnect() (bool, error) {
	d.adbkitMu.Lock()
	defer d.adbkitMu.Unlock()
	if d.adbkitServer == nil {
		slog.Debug("no adbkit server to close", "serial", d.serial)
		return false, nil
	}
	port := d.adbkitPort
	if err := d.adbkitServer.Close(); err != nil {
		slog.Error("failed to close adb bridge", "serial", d.serial, "port", port, "error", err)
		return false, errors.Wrap(err, "failed to close adbkit server")
	}
	d.adbkitServer = nil
	d.adbkitPort = 0
	slog.Debug("released adb bridge", "serial", d.serial, "port", port)
	return true, nil
}

func (d *AndroidDevice) Connect(socketAddr string) (net.Conn, error) {
	device := d.getAdbkitDevice()
	return device.OpenSocket(socketAddr)
}
