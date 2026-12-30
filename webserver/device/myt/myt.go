package myt

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"image"
	"image/jpeg"
	_ "image/png"
	"net"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"

	"cnb.cool/openmyt/myt-sdk-golang/android"
	"cnb.cool/openmyt/myt-sdk-golang/rpa"
	"github.com/uiautodev/uiautodev/webserver/device/internal/core"
)

// mytRPCTimeout bounds one HTTP/RPA operation on a MYT cloud phone.
const mytRPCTimeout = 30 * time.Second

const mytRPAExitMarker = "__UIAUTODEV_MYT_EXIT__:"

// MYTDevice is one running cloud phone on a MYT host. The host/port mapping is
// carried from the cached host registry so no operation rebuilds the SDK
// device controller (which performs a UDP probe).
type MYTDevice struct {
	machine mytMachine

	controlMu  sync.Mutex
	controlRPA rpa.RPA
}

// NewMYTDevice resolves a "<hostIP>:<cloudID>" serial from the cached registry.
func NewMYTDevice(serial string) (*MYTDevice, error) {
	hostIP, cloudID, ok := strings.Cut(serial, ":")
	if !ok || hostIP == "" || cloudID == "" {
		return nil, fmt.Errorf("invalid myt serial %q: expected <hostIP>:<cloudID>", serial)
	}
	hostIP, err := NormalizeMYTHostIP(hostIP)
	if err != nil {
		return nil, err
	}
	machine, found := mytRegistryGlobal.lookup(hostIP, cloudID)
	if !found {
		return nil, fmt.Errorf("myt cloud phone %s not found", serial)
	}
	return &MYTDevice{machine: machine}, nil
}

func (d *MYTDevice) deviceID() string {
	return "m-" + d.machine.serial()
}

func (d *MYTDevice) androidClient() android.Android {
	return android.New(d.machine.HostIP, d.machine.CloudID, d.machine.APIPort)
}

func (d *MYTDevice) apiBaseURL() string {
	return fmt.Sprintf("http://%s:%d", d.machine.HostIP, d.machine.APIPort)
}

func (d *MYTDevice) dialRPA(ctx context.Context) (rpa.RPA, error) {
	if d.machine.RPAPort <= 0 {
		return nil, errors.New("myt cloud phone has no RPA port mapping")
	}
	if ctx != nil {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
	}
	client, err := rpa.New(d.machine.HostIP, d.machine.RPAPort)
	if err != nil {
		return nil, fmt.Errorf("connect myt RPA %s:%d: %w", d.machine.HostIP, d.machine.RPAPort, err)
	}
	return client, nil
}

func (d *MYTDevice) withRPA(ctx context.Context, fn func(rpa.RPA) error) error {
	client, err := d.dialRPA(ctx)
	if err != nil {
		return err
	}
	defer client.Close()
	return fn(client)
}

func (d *MYTDevice) runRPAShell(ctx context.Context, cmd string) (string, int, error) {
	var output string
	var code int
	err := d.withRPA(ctx, func(client rpa.RPA) error {
		var err error
		output, code, err = mytExecRPA(ctx, client, cmd)
		return err
	})
	return output, code, err
}

// cleanRPCOutput removes the NUL terminator (and any embedded NULs) that the
// MYT RPA shell appends to command output.
func cleanRPCOutput(output string) string {
	return strings.ReplaceAll(output, "\x00", "")
}

// mytRPAWrappedCommand appends an exit-code marker. rpa.ExecCmd returns stdout
// only and never reports the shell exit status, so file and install commands
// would otherwise look successful when they failed.
func mytRPAWrappedCommand(cmd string) string {
	return cmd + "\n__uat_myt_rc=$?\necho '" + mytRPAExitMarker + "'\"$__uat_myt_rc\""
}

// mytParseRPAOutput extracts the command output and the marked exit code.
func mytParseRPAOutput(output string) (string, int, error) {
	output = cleanRPCOutput(output)
	idx := strings.LastIndex(output, mytRPAExitMarker)
	if idx < 0 {
		return "", -1, fmt.Errorf("RPA command output is missing exit code marker")
	}
	prefix := output[:idx]
	rest := output[idx+len(mytRPAExitMarker):]
	digits := 0
	for digits < len(rest) && rest[digits] >= '0' && rest[digits] <= '9' {
		digits++
	}
	if digits == 0 {
		return "", -1, fmt.Errorf("RPA command exit code is malformed")
	}
	code, err := strconv.Atoi(rest[:digits])
	if err != nil {
		return "", -1, fmt.Errorf("parse RPA command exit code: %w", err)
	}
	return prefix, code, nil
}

// mytExecRPA runs a raw shell command with an exit-code marker and returns its
// output plus exit status. A non-zero exit status is returned in code, not as
// an error, so callers can decide whether missing paths are acceptable.
func mytExecRPA(ctx context.Context, client rpa.RPA, cmd string) (string, int, error) {
	output, err := client.ExecCmd(ctx, mytRPAWrappedCommand(cmd), true)
	if err != nil {
		return "", -1, err
	}
	return mytParseRPAOutput(output)
}

func (d *MYTDevice) Info() core.DeviceInfo {
	props := map[string]interface{}{
		"serial":   d.machine.Name,
		"cloud_id": d.machine.CloudID,
		"host_ip":  d.machine.HostIP,
	}
	if d.machine.Status != "" {
		props["state"] = d.machine.Status
	}
	if d.machine.Image != "" {
		props["image"] = d.machine.Image
	}
	if d.machine.Width > 0 && d.machine.Height > 0 {
		props["screen_width"] = d.machine.Width
		props["screen_height"] = d.machine.Height
	}
	return core.DeviceInfo{
		Platform:   "android",
		DeviceType: core.DeviceKindMyT,
		ID:         d.deviceID(),
		Props:      props,
	}
}

func (d *MYTDevice) GetScreens() ([]core.Screen, error) {
	return []core.Screen{{ID: "0"}}, nil
}

var (
	mytSizeRe       = regexp.MustCompile(`(?:Override|Physical) size:\s*(\d+)x(\d+)`)
	mytRotationRe   = regexp.MustCompile(`Rotation(\d+)`)
	mytOrientationE = regexp.MustCompile(`orientation=(\d+)`)
)

// parseMYTScreenSize extracts the logical display size from `wm size` and
// `dumpsys input` output. The display is rotated when orientation is 90/270.
func parseMYTScreenSize(output string) (int, int, bool) {
	matches := mytSizeRe.FindAllStringSubmatch(output, -1)
	if len(matches) == 0 {
		return 0, 0, false
	}
	// `Override size` (if present) comes after Physical size.
	last := matches[len(matches)-1]
	w, errW := strconv.Atoi(last[1])
	h, errH := strconv.Atoi(last[2])
	if errW != nil || errH != nil || w <= 0 || h <= 0 {
		return 0, 0, false
	}
	rotation := 0
	if m := mytRotationRe.FindStringSubmatch(output); len(m) > 1 {
		rotation, _ = strconv.Atoi(m[1])
	} else if m := mytOrientationE.FindStringSubmatch(output); len(m) > 1 {
		rotation, _ = strconv.Atoi(m[1])
	}
	if rotation == 90 || rotation == 270 {
		return h, w, true
	}
	return w, h, true
}

func (d *MYTDevice) GetScreenSize() (int, int, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	out, code, err := d.runRPAShell(ctx, "wm size; dumpsys input | grep -m1 -E 'Orientation: Rotation|orientation='")
	if err == nil && code == 0 {
		if w, h, ok := parseMYTScreenSize(out); ok {
			return w, h, nil
		}
	}
	if d.machine.Width > 0 && d.machine.Height > 0 {
		return d.machine.Width, d.machine.Height, nil
	}
	return 0, 0, errors.New("failed to determine MYT screen size")
}

// RunShell executes a shell command on the cloud phone and checks its exit
// status. It is used by the shell API and cluster direct shell proxies.
func (d *MYTDevice) RunShell(cmdStr string, timeoutMs int64) (string, error) {
	ctx := context.Background()
	if timeoutMs > 0 {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, time.Duration(timeoutMs)*time.Millisecond)
		defer cancel()
	}
	out, code, err := d.runRPAShell(ctx, cmdStr)
	if err != nil {
		return "", err
	}
	if code != 0 {
		return out, fmt.Errorf("shell command exited with code %d", code)
	}
	return out, nil
}

func (d *MYTDevice) Tap(x, y int) error {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	err := d.androidClient().AutoClick(ctx, &android.AutoClickReq{
		Action: "tap",
		ID:     1,
		X:      x,
		Y:      y,
	})
	if err != nil {
		return fmt.Errorf("myt tap: %w", err)
	}
	return nil
}

func (d *MYTDevice) LongPress(x, y, durationMs int) error {
	if durationMs <= 0 {
		durationMs = 1000
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Duration(durationMs)*time.Millisecond+mytRPCTimeout)
	defer cancel()
	return d.withRPA(ctx, func(client rpa.RPA) error {
		if err := client.TouchDown(ctx, 1, x, y); err != nil {
			return fmt.Errorf("myt long press down: %w", err)
		}
		timer := time.NewTimer(time.Duration(durationMs) * time.Millisecond)
		defer timer.Stop()
		select {
		case <-timer.C:
		case <-ctx.Done():
			_ = client.TouchUp(context.Background(), 1, x, y)
			return ctx.Err()
		}
		if err := client.TouchUp(ctx, 1, x, y); err != nil {
			return fmt.Errorf("myt long press up: %w", err)
		}
		return nil
	})
}

func (d *MYTDevice) Swipe(x1, y1, x2, y2, durationMs int) error {
	if durationMs <= 0 {
		durationMs = 300
	}
	ctx, cancel := context.WithTimeout(context.Background(), mytRPCTimeout)
	defer cancel()
	return d.withRPA(ctx, func(client rpa.RPA) error {
		if err := client.Swipe(ctx, 1, x1, y1, x2, y2, int64(durationMs), false); err != nil {
			return fmt.Errorf("myt swipe: %w", err)
		}
		return nil
	})
}

func (d *MYTDevice) InputText(text string) error {
	if text == "" {
		return nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), mytRPCTimeout)
	defer cancel()
	return d.withRPA(ctx, func(client rpa.RPA) error {
		if err := client.SendText(ctx, text); err != nil {
			return fmt.Errorf("myt input text: %w", err)
		}
		return nil
	})
}

func (d *MYTDevice) ClearText() error {
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	out, code, err := d.runRPAShell(ctx, "input keyevent KEYCODE_MOVE_END; input keycombination KEYCODE_SHIFT_LEFT KEYCODE_MOVE_HOME; input keyevent KEYCODE_DEL")
	if err != nil {
		return err
	}
	if code != 0 {
		return fmt.Errorf("myt clear text exited with code %d: %s", code, strings.TrimSpace(out))
	}
	return nil
}

func (d *MYTDevice) PressKey(keyName core.KeyName, metaState core.MetaState) error {
	code, ok := mytAndroidKeyCode(keyName)
	if !ok {
		return fmt.Errorf("unsupported key name: %s", keyName)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	err := d.androidClient().AutoClick(ctx, &android.AutoClickReq{
		Action: "keypress",
		ID:     1,
		Code:   code,
	})
	if err != nil {
		return fmt.Errorf("myt press key %s: %w", keyName, err)
	}
	return nil
}

func (d *MYTDevice) Screenshot() (image.Image, error) {
	ctx, cancel := context.WithTimeout(context.Background(), mytRPCTimeout)
	defer cancel()
	data, err := d.androidClient().Snapshot(ctx, 80)
	if err != nil {
		return nil, fmt.Errorf("myt screenshot: %w", err)
	}
	img, _, err := image.Decode(bytes.NewReader(data))
	if err != nil {
		// The API normally returns JPEG; try JPEG as a fallback for builds
		// that only registered the decoder through image.Decode.
		if jpegImg, jpegErr := jpeg.Decode(bytes.NewReader(data)); jpegErr == nil {
			return jpegImg, nil
		}
		return nil, fmt.Errorf("decode myt screenshot: %w", err)
	}
	return img, nil
}

func (d *MYTDevice) AcquireDeviceConnect() (*core.DeviceConnectInfo, error) {
	if d.machine.ADBPort <= 0 {
		return nil, fmt.Errorf("myt cloud phone %s has no ADB port binding", d.machine.serial())
	}
	return &core.DeviceConnectInfo{
		Type:      "tcp",
		Transport: "adb",
		Endpoint:  net.JoinHostPort(d.machine.HostIP, strconv.Itoa(d.machine.ADBPort)),
	}, nil
}

func (d *MYTDevice) ReleaseDeviceConnect() (bool, error) {
	return false, nil
}

func (d *MYTDevice) Connect(socketAddr string) (net.Conn, error) {
	return nil, errors.New("myt devices expose a direct adb endpoint; socket forwarding is not supported")
}

// --- Clipboard (text only) ---

func (d *MYTDevice) doAPIGetJSON(ctx context.Context, path string, query url.Values, out any) error {
	fullURL := d.apiBaseURL() + path
	if len(query) > 0 {
		fullURL += "?" + query.Encode()
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, fullURL, nil)
	if err != nil {
		return err
	}
	resp, err := mytHTTPClient.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return fmt.Errorf("myt API returned HTTP %d", resp.StatusCode)
	}
	return json.NewDecoder(resp.Body).Decode(out)
}

var mytHTTPClient = &http.Client{}

func (d *MYTDevice) ReadClipboard() (core.ClipboardContent, error) {
	ctx, cancel := context.WithTimeout(context.Background(), core.ClipboardTimeoutMs*time.Millisecond)
	defer cancel()
	var result struct {
		Code int    `json:"code"`
		Msg  string `json:"msg"`
		Data struct {
			Text string `json:"text"`
		} `json:"data"`
	}
	if err := d.doAPIGetJSON(ctx, "/clipboard", nil, &result); err != nil {
		return core.ClipboardContent{}, fmt.Errorf("read myt clipboard: %w", err)
	}
	if result.Code != 0 && result.Code != 200 {
		return core.ClipboardContent{}, fmt.Errorf("read myt clipboard failed: code=%d msg=%s", result.Code, result.Msg)
	}
	return core.ClipboardContent{Kind: core.ClipboardKindText, Text: result.Data.Text}, nil
}

func (d *MYTDevice) WriteClipboard(content core.ClipboardContent) error {
	switch content.Kind {
	case core.ClipboardKindText:
	case core.ClipboardKindImage:
		return core.ErrClipboardImageUnsupported
	default:
		return fmt.Errorf("unsupported clipboard kind %q", content.Kind)
	}
	ctx, cancel := context.WithTimeout(context.Background(), core.ClipboardTimeoutMs*time.Millisecond)
	defer cancel()
	query := url.Values{}
	query.Set("cmd", "2")
	query.Set("text", content.Text)
	var result struct {
		Code int    `json:"code"`
		Msg  string `json:"msg"`
	}
	if err := d.doAPIGetJSON(ctx, "/clipboard", query, &result); err != nil {
		return fmt.Errorf("write myt clipboard: %w", err)
	}
	if result.Code != 0 && result.Code != 200 {
		return fmt.Errorf("write myt clipboard failed: code=%d msg=%s", result.Code, result.Msg)
	}
	return nil
}
