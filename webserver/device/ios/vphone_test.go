package ios

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/gorilla/websocket"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/uiautodev/uiautodev/webserver/device/internal/core"
)

// vphoneTestServer answers machine-socket requests like vphoned does: one
// JSON request line in, one JSON reply line out.
type vphoneTestServer struct {
	socketPath string
	listener   net.Listener
}

// newVPhoneTestServer answers machine-socket requests like vphoned does: one
// JSON request line in, one JSON reply line out. The base directory is created
// under /tmp instead of t.TempDir because macOS caps unix socket addresses at
// 104 bytes and t.TempDir paths are already close to it.
func newVPhoneTestServer(t *testing.T, handler func(t *testing.T, req map[string]any) string) *vphoneTestServer {
	t.Helper()
	base, err := os.MkdirTemp("/tmp", "vpt-")
	require.NoError(t, err)
	socketPath := filepath.Join(base, "vp.sock")
	listener, err := net.Listen("unix", socketPath)
	require.NoError(t, err)
	server := &vphoneTestServer{socketPath: socketPath, listener: listener}
	go server.serve(t, handler)
	t.Cleanup(func() {
		listener.Close()
		_ = os.RemoveAll(base)
	})
	return server
}

func (s *vphoneTestServer) serve(t *testing.T, handler func(t *testing.T, req map[string]any) string) {
	for {
		conn, err := s.listener.Accept()
		if err != nil {
			return
		}
		go func() {
			defer conn.Close()
			buf := make([]byte, 64*1024)
			n, err := conn.Read(buf)
			if err != nil {
				return
			}
			var req map[string]any
			if json.Unmarshal(buf[:n], &req) != nil {
				conn.Write([]byte(`{"ok":false,"error":"bad request"}` + "\n"))
				return
			}
			conn.Write([]byte(handler(t, req)))
		}()
	}
}

// vphoneStubCLI writes a fake vphone-cli that emits one machine entry whose
// socket is the test server's, and points VPHONE_BUNDLE_DIR at it. The fake
// library lives under the short /tmp/vp-test directory: macOS caps unix
// socket addresses at 104 bytes and t.TempDir paths overflow it.
func vphoneStubCLI(t *testing.T, udid string, socketPath string) {
	t.Helper()
	base, err := os.MkdirTemp("/tmp", "vpt-")
	require.NoError(t, err)
	t.Cleanup(func() { os.RemoveAll(base) })

	binDir := filepath.Join(base, "b")
	bundleDir := filepath.Join(binDir, "9.9.9", "VPhone.bundle", "Contents", "MacOS")
	require.NoError(t, os.MkdirAll(bundleDir, 0755))
	script := "#!/bin/sh\n" +
		"if [ \"$1\" = \"vm\" ] && [ \"$2\" = \"list\" ]; then\n" +
		"  printf '[{\"name\":\"TestMachine\",\"udid\":\"" + udid + "\",\"restoreInfo\":{\"device\":\"iPhone17,3\",\"ios\":{\"version\":\"27.2\",\"build\":\"24B119\"}}}]'\n" +
		"  exit 0\n" +
		"fi\n" +
		"exit 1\n"
	cli := filepath.Join(bundleDir, "vphone-cli")
	require.NoError(t, os.WriteFile(cli, []byte(script), 0755))

	library := filepath.Join(base, "m")
	require.NoError(t, os.MkdirAll(filepath.Join(library, "TestMachine"), 0755))
	// Symlink the test socket into the fake library so the client dials it.
	require.NoError(t, os.Symlink(socketPath, filepath.Join(library, "TestMachine", "vphone.sock")))

	t.Setenv("VPHONE_LIBRARY_ROOT", library)
	t.Setenv("VPHONE_BUNDLE_DIR", binDir)
}

// vphoneStubCLIWithList installs a fake CLI that answers `vm list` with an
// arbitrary machine-list JSON document.
func vphoneStubCLIWithList(t *testing.T, listJSON string) {
	t.Helper()
	base, err := os.MkdirTemp("/tmp", "vpt-")
	require.NoError(t, err)
	t.Cleanup(func() { os.RemoveAll(base) })

	binDir := filepath.Join(base, "b")
	bundleDir := filepath.Join(binDir, "9.9.9", "VPhone.bundle", "Contents", "MacOS")
	require.NoError(t, os.MkdirAll(bundleDir, 0755))
	script := "#!/bin/sh\n" +
		"if [ \"$1\" = \"vm\" ] && [ \"$2\" = \"list\" ]; then\n" +
		"  printf '" + listJSON + "'\n" +
		"  exit 0\n" +
		"fi\n" +
		"exit 1\n"
	require.NoError(t, os.WriteFile(filepath.Join(bundleDir, "vphone-cli"), []byte(script), 0755))
	require.NoError(t, os.MkdirAll(filepath.Join(base, "m"), 0755))
	t.Setenv("VPHONE_LIBRARY_ROOT", filepath.Join(base, "m"))
	t.Setenv("VPHONE_BUNDLE_DIR", binDir)
}

// clearVPhoneCaches drops the UDID cache and the machine-list cache so a test
// starts from a fresh lookup state.
func clearVPhoneCaches(t *testing.T) {
	t.Helper()
	t.Cleanup(func() {
		vphoneUDIDCache.Range(func(key, _ any) bool {
			vphoneUDIDCache.Delete(key)
			return true
		})
	})
	vphoneUDIDCache.Range(func(key, _ any) bool {
		vphoneUDIDCache.Delete(key)
		return true
	})
	vphoneMachineListMu.Lock()
	vphoneMachineListCache = nil
	vphoneMachineListMu.Unlock()
	vphoneRunningSerialsMu.Lock()
	vphoneRunningSerialsCache = nil
	vphoneRunningSerialsMu.Unlock()
}

// vphoneWakeSettleDelay and vphoneStreamWakeInterval would stall the wake
// tests; tests shrink both instead of sleeping.
func withVPhoneWakeSettleDelay(t *testing.T, delay time.Duration) {
	t.Helper()
	original := vphoneWakeSettleDelay
	vphoneWakeSettleDelay = delay
	t.Cleanup(func() { vphoneWakeSettleDelay = original })
}

func withVPhoneStreamWakeInterval(t *testing.T, interval time.Duration) {
	t.Helper()
	original := vphoneStreamWakeInterval
	vphoneStreamWakeInterval = interval
	t.Cleanup(func() { vphoneStreamWakeInterval = original })
}

// Running machines are discovered from the control socket instead of usbmuxd,
// because a per-machine usbmuxd socket is not registered with the system one.
func TestListRunningVPhoneSerials(t *testing.T) {
	clearVPhoneCaches(t)
	var pings atomic.Int64
	server := newVPhoneTestServer(t, func(t *testing.T, req map[string]any) string {
		assert.Equal(t, "ping", req["t"])
		pings.Add(1)
		return `{"ok":true}` + "\n"
	})
	vphoneStubCLIWithList(t, `[{"name":"Running","udid":"UDID-RUNNING"},`+
		`{"name":"Stopped","udid":"UDID-STOPPED"},`+
		`{"name":"Stale","udid":"UDID-STALE"},{"name":"","udid":""}]`)

	library := VPhoneLibraryRoot()
	for _, name := range []string{"Running", "Stopped", "Stale"} {
		require.NoError(t, os.MkdirAll(filepath.Join(library, name), 0755))
	}
	// The running machine answers; the stopped one has no socket and the stale
	// one points at a socket path that no process owns.
	require.NoError(t, os.Symlink(server.socketPath, filepath.Join(library, "Running", "vphone.sock")))
	require.NoError(t, os.Symlink(filepath.Join(library, "missing.sock"), filepath.Join(library, "Stale", "vphone.sock")))

	serials, err := listRunningVPhoneSerials(context.Background())
	require.NoError(t, err)
	assert.Equal(t, []string{"UDID-RUNNING"}, serials)

	// A second poll within the cache TTL reuses the probe result.
	serials, err = listRunningVPhoneSerials(context.Background())
	require.NoError(t, err)
	assert.Equal(t, []string{"UDID-RUNNING"}, serials)
	assert.Equal(t, int64(1), pings.Load())
}

func TestListRunningVPhoneSerialsProbeTimeout(t *testing.T) {
	clearVPhoneCaches(t)
	oldTimeout := vphoneProbeTimeout
	vphoneProbeTimeout = 50 * time.Millisecond
	t.Cleanup(func() { vphoneProbeTimeout = oldTimeout })

	base, err := os.MkdirTemp("/tmp", "vpt-")
	require.NoError(t, err)
	t.Cleanup(func() { os.RemoveAll(base) })
	socketPath := filepath.Join(base, "stalled.sock")
	listener, err := net.Listen("unix", socketPath)
	require.NoError(t, err)
	t.Cleanup(func() { listener.Close() })
	// Never accept or reply: connections queue in the backlog and the ping
	// must time out instead of listing the machine.
	vphoneStubCLIWithList(t, `[{"name":"Stalled","udid":"UDID-STALLED"}]`)
	library := VPhoneLibraryRoot()
	require.NoError(t, os.MkdirAll(filepath.Join(library, "Stalled"), 0755))
	require.NoError(t, os.Symlink(socketPath, filepath.Join(library, "Stalled", "vphone.sock")))

	start := time.Now()
	serials, err := listRunningVPhoneSerials(context.Background())
	require.NoError(t, err)
	assert.Empty(t, serials)
	assert.Less(t, time.Since(start), time.Second)
}

func TestListRunningVPhoneSerialsWithoutCLI(t *testing.T) {
	t.Setenv("VPHONE_BUNDLE_DIR", filepath.Join(t.TempDir(), "missing"))
	clearVPhoneCaches(t)
	serials, err := listRunningVPhoneSerials(context.Background())
	require.NoError(t, err)
	assert.Empty(t, serials)
}

func TestVPhoneClientTap(t *testing.T) {
	server := newVPhoneTestServer(t, func(t *testing.T, req map[string]any) string {
		assert.Equal(t, "tap", req["t"])
		assert.InEpsilon(t, float64(100), req["x"], 0)
		assert.InEpsilon(t, float64(200), req["y"], 0)
		assert.Equal(t, false, req["screen"], "tap must not attach a preview screenshot")
		return `{"ok":true}` + "\n"
	})
	vphoneStubCLI(t, "0000FE01-9F706D2A0802C953", server.socketPath)

	client, err := NewVPhoneClient("0000FE01-9F706D2A0802C953")
	require.NoError(t, err)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	require.NoError(t, client.TapPixels(ctx, 100, 200))
}

func TestVPhoneClientErrors(t *testing.T) {
	server := newVPhoneTestServer(t, func(t *testing.T, req map[string]any) string {
		return `{"ok":false,"error":"unknown key: f5"}` + "\n"
	})
	vphoneStubCLI(t, "0000FE01-9F706D2A0802C953", server.socketPath)

	client, err := NewVPhoneClient("0000FE01-9F706D2A0802C953")
	require.NoError(t, err)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	// A key outside the mapping is refused before reaching the machine.
	err = client.PressKey(ctx, "caps_lock", core.MetaNone)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "unsupported key")
}

func TestVPhonePressKeyMapping(t *testing.T) {
	var hidKeys []string
	var buttons []string
	var typed []string
	server := newVPhoneTestServer(t, func(t *testing.T, req map[string]any) string {
		if req["t"] == "key" {
			assert.Equal(t, false, req["screen"], "key must not attach a preview screenshot")
			hidKeys = append(hidKeys, req["name"].(string))
			return `{"ok":true}` + "\n"
		}
		switch req["method"] {
		case "input.button":
			buttons = append(buttons, req["params"].(map[string]any)["name"].(string))
			return `{"ok":true,"result":{"button":"volume-up"}}` + "\n"
		case "input.type":
			typed = append(typed, req["params"].(map[string]any)["text"].(string))
			return `{"ok":true,"result":{"sent":1,"method":"unicode_hid"}}` + "\n"
		}
		t.Errorf("unexpected request %v", req)
		return `{"ok":false,"error":"unexpected"}` + "\n"
	})
	vphoneStubCLI(t, "0000FE01-9F706D2A0802C953", server.socketPath)

	client, err := NewVPhoneClient("0000FE01-9F706D2A0802C953")
	require.NoError(t, err)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	// Home and power are socket HID keys.
	require.NoError(t, client.PressKey(ctx, core.KeyHome, core.MetaNone))
	require.NoError(t, client.PressKey(ctx, core.KeyPower, core.MetaNone))
	// Volume goes through vphoned's input.button; the socket's volup/voldown
	// names do not reach the guest audio route.
	require.NoError(t, client.PressKey(ctx, core.KeyVolumeUp, core.MetaNone))
	require.NoError(t, client.PressKey(ctx, core.KeyVolumeDown, core.MetaNone))
	// Hardware buttons do not take modifiers.
	require.Error(t, client.PressKey(ctx, core.KeyVolumeUp, core.MetaCtrl))
	// Backspace is a keyboard key mapped to vphoned's delete.
	require.NoError(t, client.PressKey(ctx, core.KeyBackspace, core.MetaNone))
	// Single letters pass through, and modifiers combine into the key name.
	require.NoError(t, client.PressKey(ctx, core.KeyName("a"), core.MetaMeta|core.MetaShift))
	require.NoError(t, client.PressKey(ctx, core.KeyEnter, core.MetaCtrl))
	// Digits and punctuation have no vphoned key name, so they are typed as
	// characters with Shift resolved like a US keyboard.
	require.NoError(t, client.PressKey(ctx, core.KeyName("5"), core.MetaNone))
	require.NoError(t, client.PressKey(ctx, core.KeyName("1"), core.MetaShift))
	require.NoError(t, client.PressKey(ctx, core.KeyComma, core.MetaNone))
	require.NoError(t, client.PressKey(ctx, core.KeyPeriod, core.MetaShift))
	require.NoError(t, client.PressKey(ctx, core.KeyAt, core.MetaNone))
	// Non-Shift modifiers cannot be expressed on a typed character.
	require.Error(t, client.PressKey(ctx, core.KeyName("5"), core.MetaCtrl))
	assert.Equal(t, []string{"home", "power", "delete", "shift+cmd+a", "ctrl+return"}, hidKeys)
	assert.Equal(t, []string{"volume-up", "volume-down"}, buttons)
	assert.Equal(t, []string{"5", "!", ",", ">", "@"}, typed)
}

func TestVPhoneSwipeScalesPointsToPixels(t *testing.T) {
	server := newVPhoneTestServer(t, func(t *testing.T, req map[string]any) string {
		switch req["method"] {
		case "device.screen":
			return `{"ok":true,"result":{"width":393,"height":852,"scale":3,"locked":false,"screen_off":false}}` + "\n"
		}
		assert.Equal(t, "swipe", req["t"])
		assert.Equal(t, false, req["screen"])
		assert.InEpsilon(t, float64(300), req["x1"], 0)
		assert.InEpsilon(t, float64(600), req["y1"], 0)
		assert.InEpsilon(t, float64(900), req["x2"], 0)
		assert.InEpsilon(t, float64(1800), req["y2"], 0)
		assert.InEpsilon(t, float64(400), req["ms"], 0)
		return `{"ok":true}` + "\n"
	})
	vphoneStubCLI(t, "0000FE01-9F706D2A0802C953", server.socketPath)

	require.NoError(t, vphoneSwipe("0000FE01-9F706D2A0802C953", 100, 200, 300, 600, 400))
}

// Live view drags stream touch down/move/up over the screen websocket instead
// of replaying a swipe after release; each message becomes one input.touch RPC
// with coordinates normalized to the screen.
func TestVPhoneDeviceStreamsTouchesOverControlMessage(t *testing.T) {
	withVPhoneWakeSettleDelay(t, time.Millisecond)
	var mu sync.Mutex
	var methods []string
	var phases []string
	var xs, ys []float64
	server := newVPhoneTestServer(t, func(t *testing.T, req map[string]any) string {
		assert.Equal(t, "rpc", req["t"])
		method := req["method"].(string)
		mu.Lock()
		methods = append(methods, method)
		mu.Unlock()
		if method == "device.screen" {
			return `{"ok":true,"result":{"width":393,"height":852,"scale":3,"locked":false,"screen_off":false}}` + "\n"
		}
		assert.Equal(t, "input.touch", method)
		params := req["params"].(map[string]any)
		assert.Equal(t, true, params["normalized"])
		mu.Lock()
		phases = append(phases, params["phase"].(string))
		xs = append(xs, params["x"].(float64))
		ys = append(ys, params["y"].(float64))
		mu.Unlock()
		return `{"ok":true}` + "\n"
	})
	vphoneStubCLI(t, "0000FE01-9F706D2A0802C953", server.socketPath)
	device := NewVPhoneDevice("0000FE01-9F706D2A0802C953")

	ctx := context.Background()
	messages := []string{
		`{"type":"touch","action":"down","x":100,"y":200,"screenWidth":400,"screenHeight":800}`,
		`{"type":"touch","action":"move","x":200,"y":400,"screenWidth":400,"screenHeight":800}`,
		`{"type":"touch","action":"up","x":500,"y":800,"screenWidth":400,"screenHeight":800}`,
	}
	for _, message := range messages {
		require.NoError(t, device.HandleControlMessage(ctx, []byte(message)))
	}

	mu.Lock()
	assert.Equal(t, []string{"down", "move", "up"}, phases)
	assert.Equal(t, []float64{0.25, 0.5, 1}, xs)
	assert.Equal(t, []float64{0.25, 0.5, 1}, ys)
	assert.Equal(t, []string{"device.screen", "input.touch", "input.touch", "input.touch"}, methods)
	mu.Unlock()

	require.Error(t, device.HandleControlMessage(ctx, []byte("not json")))
	require.Error(t, device.HandleControlMessage(ctx, []byte(`{"type":"key","action":"down"}`)))
	require.Error(t, device.HandleControlMessage(ctx, []byte(`{"type":"touch","action":"hover","x":1,"y":1,"screenWidth":400,"screenHeight":800}`)))
	// A zero screen size would divide by zero during normalization.
	require.Error(t, device.HandleControlMessage(ctx, []byte(`{"type":"touch","action":"down","x":1,"y":1,"screenWidth":0,"screenHeight":800}`)))
}

// A touch down sent while the guest auto-locked must wake and settle before
// pressing, like the tap path; later move/up phases skip the screen query so
// the live drag stays responsive.
func TestVPhoneDeviceStreamTouchWakesLockedScreenOnDown(t *testing.T) {
	withVPhoneWakeSettleDelay(t, 5*time.Millisecond)
	var methods []string
	server := newVPhoneTestServer(t, func(t *testing.T, req map[string]any) string {
		method := req["method"].(string)
		switch method {
		case "device.screen":
			methods = append(methods, method)
			return `{"ok":true,"result":{"width":393,"height":852,"scale":3,"locked":true,"screen_off":true}}` + "\n"
		case "screen.unlock":
			methods = append(methods, method)
			return `{"ok":true,"result":{"locked":false,"screen_off":false}}` + "\n"
		case "input.touch":
			params := req["params"].(map[string]any)
			methods = append(methods, "input.touch:"+params["phase"].(string))
			return `{"ok":true}` + "\n"
		}
		t.Errorf("unexpected method %s", method)
		return `{"ok":false,"error":"unexpected"}` + "\n"
	})
	vphoneStubCLI(t, "0000FE01-9F706D2A0802C953", server.socketPath)
	device := NewVPhoneDevice("0000FE01-9F706D2A0802C953")

	ctx := context.Background()
	require.NoError(t, device.HandleControlMessage(ctx, []byte(`{"type":"touch","action":"down","x":100,"y":200,"screenWidth":400,"screenHeight":800}`)))
	require.NoError(t, device.HandleControlMessage(ctx, []byte(`{"type":"touch","action":"move","x":200,"y":400,"screenWidth":400,"screenHeight":800}`)))
	require.NoError(t, device.HandleControlMessage(ctx, []byte(`{"type":"touch","action":"up","x":200,"y":400,"screenWidth":400,"screenHeight":800}`)))
	assert.Equal(t, []string{"device.screen", "screen.unlock", "input.touch:down", "input.touch:move", "input.touch:up"}, methods)
}

// The backend tracks one virtual finger per websocket session: stray moves and
// ups are dropped, a repeated down releases the old touch first, and a session
// ending mid-drag releases the finger at its last position.
func TestVPhoneDeviceNormalizesAndReleasesTouches(t *testing.T) {
	withVPhoneWakeSettleDelay(t, time.Millisecond)
	var phases []string
	var xs, ys []float64
	server := newVPhoneTestServer(t, func(t *testing.T, req map[string]any) string {
		method := req["method"].(string)
		if method == "device.screen" {
			return `{"ok":true,"result":{"width":393,"height":852,"scale":3,"locked":false,"screen_off":false}}` + "\n"
		}
		assert.Equal(t, "input.touch", method)
		params := req["params"].(map[string]any)
		phases = append(phases, params["phase"].(string))
		xs = append(xs, params["x"].(float64))
		ys = append(ys, params["y"].(float64))
		return `{"ok":true}` + "\n"
	})
	vphoneStubCLI(t, "0000FE01-9F706D2A0802C953", server.socketPath)
	device := NewVPhoneDevice("0000FE01-9F706D2A0802C953")
	ctx := context.Background()

	down := `{"type":"touch","action":"down","x":100,"y":200,"screenWidth":400,"screenHeight":800}`
	move := `{"type":"touch","action":"move","x":200,"y":400,"screenWidth":400,"screenHeight":800}`
	up := `{"type":"touch","action":"up","x":200,"y":400,"screenWidth":400,"screenHeight":800}`

	// Moves and ups without a down have no gesture to continue or end.
	require.NoError(t, device.HandleControlMessage(ctx, []byte(move)))
	require.NoError(t, device.HandleControlMessage(ctx, []byte(up)))
	assert.Empty(t, phases)

	// Session disconnect while the finger is still down releases it where the
	// last move left it.
	require.NoError(t, device.HandleControlMessage(ctx, []byte(down)))
	require.NoError(t, device.HandleControlMessage(ctx, []byte(move)))
	require.NoError(t, device.ReleaseControl(ctx))
	// Repeated cleanup and late moves after release are no-ops.
	require.NoError(t, device.ReleaseControl(ctx))
	require.NoError(t, device.HandleControlMessage(ctx, []byte(move)))

	// A repeated down releases the stale touch before pressing the new spot.
	require.NoError(t, device.HandleControlMessage(ctx, []byte(down)))
	require.NoError(t, device.HandleControlMessage(ctx, []byte(`{"type":"touch","action":"down","x":300,"y":600,"screenWidth":400,"screenHeight":800}`)))
	require.NoError(t, device.HandleControlMessage(ctx, []byte(`{"type":"touch","action":"up","x":300,"y":600,"screenWidth":400,"screenHeight":800}`)))
	require.NoError(t, device.ReleaseControl(ctx))

	assert.Equal(t, []string{"down", "move", "up", "down", "up", "down", "up"}, phases)
	assert.Equal(t, []float64{0.25, 0.5, 0.5, 0.25, 0.25, 0.75, 0.75}, xs)
	assert.Equal(t, []float64{0.25, 0.5, 0.5, 0.25, 0.25, 0.75, 0.75}, ys)
}

func TestCheckVPhoneRunningNotRunning(t *testing.T) {
	base, err := os.MkdirTemp("/tmp", "vpt-")
	require.NoError(t, err)
	t.Cleanup(func() { os.RemoveAll(base) })
	// A machine entry with no control socket, as when the VM is stopped.
	bundleDir := filepath.Join(base, "b", "1.0.0", "VPhone.bundle", "Contents", "MacOS")
	require.NoError(t, os.MkdirAll(bundleDir, 0755))
	require.NoError(t, os.WriteFile(filepath.Join(bundleDir, "vphone-cli"), []byte("#!/bin/sh\n"), 0755))
	library := filepath.Join(base, "m")
	require.NoError(t, os.MkdirAll(filepath.Join(library, "TestMachine"), 0755))
	t.Setenv("VPHONE_BUNDLE_DIR", filepath.Join(base, "b"))
	t.Setenv("VPHONE_LIBRARY_ROOT", library)
	// Drop cached machine names so the stub list is used for this UDID.
	vphoneMachineNames.Range(func(key, _ any) bool {
		vphoneMachineNames.Delete(key)
		return true
	})

	require.ErrorIs(t, CheckVPhoneRunning("0000FE01-9F706D2A0802C953"), ErrVPhoneNotRunning)
}

func TestVPhoneEmptyScreenshotIsError(t *testing.T) {
	server := newVPhoneTestServer(t, func(t *testing.T, req map[string]any) string {
		return `{"ok":true,"result":{"data":""}}` + "\n"
	})
	vphoneStubCLI(t, "0000FE01-9F706D2A0802C953", server.socketPath)

	client, err := NewVPhoneClient("0000FE01-9F706D2A0802C953")
	require.NoError(t, err)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	_, err = client.Screenshot(ctx, 0, 0)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "empty screenshot")
}

func TestVPhoneUITreeToNode(t *testing.T) {
	server := newVPhoneTestServer(t, func(t *testing.T, req map[string]any) string {
		assert.Equal(t, "ui.tree", req["method"])
		params := req["params"].(map[string]any)
		assert.Equal(t, true, params["nested"])
		return `{"ok":true,"result":{"format":"nested","status":"partial","roots":[` +
			`{"id":"ax-0","role":"UIApplication","label":"App","identifier":"app","frame":{"x":0,"y":0,"width":393,"height":852},"depth":0,"children":[` +
			`{"id":"ax-1","role":"button","label":"Settings","identifier":"btn-1","value":"on","enabled":false,"clickable":true,"frame":{"x":16,"y":100,"width":133,"height":40},"depth":1,"children":[` +
			`{"id":"ax-2","role":"label","label":"Wi-Fi","frame":{"x":16,"y":150,"width":50,"height":20},"depth":2,"children":[]}` +
			`]},` +
			`{"ref":"ax-1","cycle":false},` +
			`{"id":"ax-3","role":"view","frame":null,"depth":1,"children":[]}` +
			`]}` +
			`]}}` + "\n"
	})
	vphoneStubCLI(t, "0000FE01-9F706D2A0802C953", server.socketPath)

	client, err := NewVPhoneClient("0000FE01-9F706D2A0802C953")
	require.NoError(t, err)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	root, err := client.UITree(ctx, 0)
	require.NoError(t, err)
	assert.Equal(t, core.DefaultRootTagName, root.TagName)
	assert.Equal(t, "partial", root.Props["status"])
	require.Len(t, root.Children, 1)
	app := root.Children[0]
	assert.Equal(t, "UIApplication", app.TagName)
	assert.Equal(t, "App", app.Props["label"])
	assert.Equal(t, "app", app.Props["rawIdentifier"])
	assert.Equal(t, 393, app.Rect.Width)
	require.Len(t, app.Children, 3)
	button := app.Children[0]
	assert.Equal(t, "button", button.TagName)
	assert.Equal(t, "Settings", button.Props["label"])
	assert.Equal(t, "btn-1", button.Props["rawIdentifier"])
	assert.Equal(t, "on", button.Props["value"])
	assert.Equal(t, "0", button.Props["enabled"])
	assert.Equal(t, "true", button.Props["clickable"])
	assert.NotContains(t, app.Props, "enabled")
	assert.Equal(t, 16, button.Rect.X)
	require.Len(t, button.Children, 1)
	assert.Equal(t, "Wi-Fi", button.Children[0].Props["label"])
	// Repeated nodes stay as ref leaves instead of recursing.
	ref := app.Children[1]
	assert.Equal(t, "ref", ref.TagName)
	assert.Equal(t, "ax-1", ref.Props["ref"])
	assert.Equal(t, "0", ref.Props["cycle"])
	assert.Empty(t, ref.Children)
	// A missing frame yields a zero rect.
	assert.Equal(t, core.Rect{}, app.Children[2].Rect)
	// The root frame unions the child roots.
	assert.Equal(t, 393, root.Rect.Width)
	assert.Equal(t, 852, root.Rect.Height)
}

func TestVPhoneUITreeLegacyFlatFallback(t *testing.T) {
	server := newVPhoneTestServer(t, func(t *testing.T, req map[string]any) string {
		assert.Equal(t, "ui.tree", req["method"])
		params := req["params"].(map[string]any)
		assert.Equal(t, true, params["nested"])
		return `{"ok":true,"result":{"truncated":false,"elements":[` +
			`{"label":"Settings","value":"on","role":"button","identifier":"btn-1","enabled":true,"clickable":true,"frame":{"x":16,"y":100,"width":133,"height":40}},` +
			`{"label":"NoEnabledField","role":"button","frame":{"x":16,"y":150,"width":133,"height":40}},` +
			`{"label":"Disabled","role":"button","enabled":false,"frame":{"x":16,"y":200,"width":133,"height":40}},` +
			`{"label":"","role":"element","enabled":true,"frame":null}]}}` + "\n"
	})
	vphoneStubCLI(t, "0000FE01-9F706D2A0802C953", server.socketPath)

	client, err := NewVPhoneClient("0000FE01-9F706D2A0802C953")
	require.NoError(t, err)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	root, err := client.UITree(ctx, 0)
	require.NoError(t, err)
	assert.Equal(t, core.DefaultRootTagName, root.TagName)
	require.Len(t, root.Children, 3)
	child := root.Children[0]
	assert.Equal(t, "button", child.TagName)
	assert.Equal(t, "Settings", child.Props["label"])
	assert.Equal(t, "on", child.Props["value"])
	assert.Equal(t, "btn-1", child.Props["rawIdentifier"])
	assert.Equal(t, "1", child.Props["enabled"])
	assert.Equal(t, "true", child.Props["clickable"])
	assert.Equal(t, 16, child.Rect.X)
	// An element without an enabled field must not be reported disabled, and
	// an explicit false must be.
	assert.NotContains(t, root.Children[1].Props, "enabled")
	assert.Equal(t, "0", root.Children[2].Props["enabled"])
	// The root frame unions the children.
	assert.Equal(t, 16+133, root.Rect.Width)
}

func TestVPhoneUITreeRejectsUnknownResponse(t *testing.T) {
	for name, result := range map[string]string{
		"empty":         `{}`,
		"unknownFormat": `{"format":"flat","elements":[]}`,
	} {
		t.Run(name, func(t *testing.T) {
			server := newVPhoneTestServer(t, func(t *testing.T, req map[string]any) string {
				return `{"ok":true,"result":` + result + `}` + "\n"
			})
			vphoneStubCLI(t, "0000FE01-9F706D2A0802C953", server.socketPath)
			client, err := NewVPhoneClient("0000FE01-9F706D2A0802C953")
			require.NoError(t, err)
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			_, err = client.UITree(ctx, 0)
			require.Error(t, err)
			assert.Contains(t, err.Error(), "unsupported vphone ui.tree response")
		})
	}
}

func TestVPhoneHomeScreenTreeErrorMapping(t *testing.T) {
	cases := []struct {
		name     string
		message  string
		wantHome bool
	}{
		{"legacyForeground", "Cannot verify the foreground application", true},
		{"nestedForeground", "Cannot verify foreground application and PID", true},
		{"otherCannotVerify", "Cannot verify certificate chain", false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			server := newVPhoneTestServer(t, func(t *testing.T, req map[string]any) string {
				switch req["method"] {
				case "device.screen":
					return `{"ok":true,"result":{"width":393,"height":852,"scale":3,"locked":false,"screen_off":false}}` + "\n"
				case "ui.tree":
					return `{"ok":false,"error":"` + tc.message + `"}` + "\n"
				}
				t.Errorf("unexpected request %v", req)
				return `{"ok":false,"error":"unexpected"}` + "\n"
			})
			vphoneStubCLI(t, "0000FE01-9F706D2A0802C953", server.socketPath)
			_, err := vphoneUITreeDump("0000FE01-9F706D2A0802C953")
			require.Error(t, err)
			if tc.wantHome {
				assert.ErrorIs(t, err, errVPhoneHomeScreenTree)
			} else {
				assert.False(t, errors.Is(err, errVPhoneHomeScreenTree))
			}
		})
	}
}

func TestVPhoneScreenshot(t *testing.T) {
	server := newVPhoneTestServer(t, func(t *testing.T, req map[string]any) string {
		params := req["params"].(map[string]any)
		assert.InEpsilon(t, float64(400), params["max_dimension"], 0)
		assert.InEpsilon(t, 0.6, params["quality"], 0)
		return `{"ok":true,"result":{"data":"/9j/4AAQSkZJRgABAQAAAQABAAD/2wBDAAgGBgcGBQgHBwcJCQgKDBQNDAsLDBkSEw8UHRofHh0aHBwcJC4nICIsIxwcKDcpLDAxNDQ0Hyc5PTgyPC4zNDL/wAALCAABAAEBAREA/8QAFAABAQAAAAAAAAAAAAAAAAAAAAX/xAAUEAEAAAAAAAAAAAAAAAAAAAAA/8QAFAEBAAAAAAAAAAAAAAAAAAAAAP/EABQRAQAAAAAAAAAAAAAAAAAAAAD/2gAMAwEAAhEDEQA/AJgA/9k="}}` + "\n"
	})
	vphoneStubCLI(t, "0000FE01-9F706D2A0802C953", server.socketPath)

	client, err := NewVPhoneClient("0000FE01-9F706D2A0802C953")
	require.NoError(t, err)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	data, err := client.Screenshot(ctx, 400, 0.6)
	require.NoError(t, err)
	assert.NotEmpty(t, data)
}

func TestVPhoneTapWakesLockedScreen(t *testing.T) {
	var methods []string
	server := newVPhoneTestServer(t, func(t *testing.T, req map[string]any) string {
		if req["t"] == "tap" {
			methods = append(methods, "tap")
			assert.InEpsilon(t, float64(30), req["x"], 0, "points must be scaled to pixels")
			assert.InEpsilon(t, float64(60), req["y"], 0, "points must be scaled to pixels")
			return `{"ok":true}` + "\n"
		}
		method := req["method"].(string)
		methods = append(methods, method)
		switch method {
		case "device.screen":
			return `{"ok":true,"result":{"width":393,"height":852,"scale":3,"locked":true,"screen_off":true}}` + "\n"
		case "screen.unlock":
			return `{"ok":true,"result":{"locked":false,"screen_off":false}}` + "\n"
		default:
			t.Errorf("unexpected method %s", method)
			return `{"ok":false,"error":"unexpected"}` + "\n"
		}
	})
	vphoneStubCLI(t, "0000FE01-9F706D2A0802C953", server.socketPath)

	require.NoError(t, vphoneTap("0000FE01-9F706D2A0802C953", 10, 20))
	assert.Equal(t, []string{"device.screen", "screen.unlock", "tap"}, methods)
}

// A UI tree or screenshot taken right after a wake lands in the lock-screen
// dismissal, so both must wait for the settle delay before their request.
func TestVPhoneUITreeAndScreenshotSettleAfterWake(t *testing.T) {
	withVPhoneWakeSettleDelay(t, 25*time.Millisecond)
	for name, fn := range map[string]func(udid string) error{
		"uitree": func(udid string) error {
			_, err := vphoneUITreeDump(udid)
			return err
		},
		"screenshot": func(udid string) error {
			_, err := vphoneScreenshot(udid, 0)
			return err
		},
	} {
		t.Run(name, func(t *testing.T) {
			finalMethod := "screen.screenshot"
			if name == "uitree" {
				finalMethod = "ui.tree"
			}
			var methods []string
			server := newVPhoneTestServer(t, func(t *testing.T, req map[string]any) string {
				if req["t"] == "rpc" {
					method := req["method"].(string)
					methods = append(methods, method)
					switch method {
					case "device.screen":
						return `{"ok":true,"result":{"width":393,"height":852,"scale":3,"locked":true,"screen_off":true}}` + "\n"
					case "screen.unlock":
						return `{"ok":true,"result":{"locked":false,"screen_off":false}}` + "\n"
					case "ui.tree":
						return `{"ok":true,"result":{"format":"nested","roots":[]}}` + "\n"
					case "screen.screenshot":
						data := "iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAYAAAAfFcSJAAAADUlEQVR42mNk+M9QDwADhgGAWjR9awAAAABJRU5ErkJggg=="
						return `{"ok":true,"result":{"data":"` + data + `"}}` + "\n"
					}
				}
				t.Errorf("unexpected request %v", req)
				return `{"ok":false,"error":"unexpected"}` + "\n"
			})
			vphoneStubCLI(t, "0000FE01-9F706D2A0802C953", server.socketPath)

			require.NoError(t, fn("0000FE01-9F706D2A0802C953"))
			assert.Equal(t, []string{"device.screen", "screen.unlock", finalMethod}, methods)
		})
	}
}

// Keyboard keys must wake the guest first: input sent to an off display is
// silently dropped. Hardware buttons go through as they are.
func TestVPhonePressKeyWakesForKeyboardKeys(t *testing.T) {
	withVPhoneWakeSettleDelay(t, 5*time.Millisecond)
	var methods []string
	server := newVPhoneTestServer(t, func(t *testing.T, req map[string]any) string {
		if req["t"] == "key" {
			methods = append(methods, "key:"+req["name"].(string))
			return `{"ok":true}` + "\n"
		}
		method := req["method"].(string)
		methods = append(methods, method)
		switch method {
		case "device.screen":
			return `{"ok":true,"result":{"width":393,"height":852,"scale":3,"locked":true,"screen_off":true}}` + "\n"
		case "screen.unlock":
			return `{"ok":true,"result":{"locked":false,"screen_off":false}}` + "\n"
		}
		t.Errorf("unexpected method %s", method)
		return `{"ok":false,"error":"unexpected"}` + "\n"
	})
	vphoneStubCLI(t, "0000FE01-9F706D2A0802C953", server.socketPath)

	// Backspace is a keyboard key: wake, settle, then send.
	require.NoError(t, vphonePressKey("0000FE01-9F706D2A0802C953", core.KeyBackspace, core.MetaNone))
	assert.Equal(t, []string{"device.screen", "screen.unlock", "key:delete"}, methods)

	// Power is a hardware button that wakes the screen itself: no wake round
	// trip, the key goes straight through.
	methods = nil
	require.NoError(t, vphonePressKey("0000FE01-9F706D2A0802C953", core.KeyPower, core.MetaNone))
	assert.Equal(t, []string{"key:power"}, methods)
}

// A stream that outlives the guest's idle timeout must re-wake: an off display
// captures as pure black and the frame dedup would leave the page dark.
func TestVPhoneScreenshotStreamRewakesLockedScreen(t *testing.T) {
	withVPhoneWakeSettleDelay(t, 1*time.Millisecond)
	withVPhoneStreamWakeInterval(t, 40*time.Millisecond)

	var mu sync.Mutex
	screen := vphoneScreen{Width: 393, Height: 852, Scale: 3, Locked: true, ScreenOff: true}
	var unlocks atomic.Int64
	// The guest locks again after one screenshot frame, simulating the idle
	// timeout striking while the live view stays open.
	var relock atomic.Int64
	relock.Store(1)
	upgrader := websocket.Upgrader{}
	server := newVPhoneTestServer(t, func(t *testing.T, req map[string]any) string {
		if req["t"] == "rpc" {
			method := req["method"].(string)
			switch method {
			case "device.screen":
				mu.Lock()
				locked := screen.Locked
				mu.Unlock()
				return `{"ok":true,"result":{"width":393,"height":852,"scale":3,"locked":` +
					strconv.FormatBool(locked) + `,"screen_off":` + strconv.FormatBool(locked) + `}}` + "\n"
			case "screen.unlock":
				mu.Lock()
				unlocks.Add(1)
				screen.Locked = false
				mu.Unlock()
				return `{"ok":true,"result":{"locked":false,"screen_off":false}}` + "\n"
			case "display.auto_lock":
				// Simulate an older vphoned without the auto-lock methods so
				// the stream keeps its periodic wake fallback.
				return `{"ok":false,"error":"unknown method"}` + "\n"
			case "screen.screenshot":
				mu.Lock()
				if relock.CompareAndSwap(1, 0) {
					screen.Locked = true
					screen.ScreenOff = true
				}
				mu.Unlock()
				data := "iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAYAAAAfFcSJAAAADUlEQVR42mNk+M9QDwADhgGAWjR9awAAAABJRU5ErkJggg=="
				return `{"ok":true,"result":{"data":"` + data + `"}}` + "\n"
			}
		}
		t.Errorf("unexpected request %v", req)
		return `{"ok":false,"error":"unexpected"}` + "\n"
	})
	vphoneStubCLI(t, "0000FE01-9F706D2A0802C953", server.socketPath)

	ws := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		conn, err := upgrader.Upgrade(w, r, nil)
		if err != nil {
			return
		}
		defer conn.Close()
		ctx, cancel := context.WithTimeout(context.Background(), 800*time.Millisecond)
		defer cancel()
		_ = vphoneScreenshotStream(ctx, "0000FE01-9F706D2A0802C953", conn)
	}))
	defer ws.Close()

	url := "ws" + strings.TrimPrefix(ws.URL, "http")
	conn, _, err := websocket.DefaultDialer.Dial(url, nil)
	require.NoError(t, err)
	defer conn.Close()

	// The stream answers the open with a Wake; then the guest locks again and
	// the periodic check inside the loop must unlock it a second time.
	deadline := time.Now().Add(2 * time.Second)
	for {
		count := unlocks.Load()
		if count >= 2 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("stream never re-woke the locked screen; unlocks=%d", count)
		}
		time.Sleep(10 * time.Millisecond)
	}
	_ = conn.Close()
}

func TestVPhoneTapSkipsWakeWhenAwake(t *testing.T) {
	var methods []string
	server := newVPhoneTestServer(t, func(t *testing.T, req map[string]any) string {
		if req["t"] == "tap" {
			methods = append(methods, "tap")
			return `{"ok":true}` + "\n"
		}
		method := req["method"].(string)
		methods = append(methods, method)
		switch method {
		case "device.screen":
			return `{"ok":true,"result":{"width":393,"height":852,"scale":3,"locked":false,"screen_off":false}}` + "\n"
		default:
			t.Errorf("unexpected method %s", method)
			return `{"ok":false,"error":"unexpected"}` + "\n"
		}
	})
	vphoneStubCLI(t, "0000FE01-9F706D2A0802C953", server.socketPath)

	require.NoError(t, vphoneTap("0000FE01-9F706D2A0802C953", 10, 20))
	assert.Equal(t, []string{"device.screen", "tap"}, methods)
}

func TestCompareVersionStrings(t *testing.T) {
	assert.Greater(t, compareVersionStrings("2.19.0", "2.9.0"), 0)
	assert.Less(t, compareVersionStrings("2.9.0", "2.19.0"), 0)
	assert.Equal(t, 0, compareVersionStrings("2.19.0", "2.19.0"))
	assert.Greater(t, compareVersionStrings("2.19.1", "2.19.0"), 0)
	assert.Greater(t, compareVersionStrings("3.0", "2.99.99"), 0)
}

func TestVPhoneCLIPathPicksNewestBundle(t *testing.T) {
	base := t.TempDir()
	for _, version := range []string{"2.9.0", "2.19.0", "2.18.5"} {
		dir := filepath.Join(base, version, "VPhone.bundle", "Contents", "MacOS")
		require.NoError(t, os.MkdirAll(dir, 0755))
		require.NoError(t, os.WriteFile(filepath.Join(dir, "vphone-cli"), []byte("#!/bin/sh\n"), 0755))
	}
	// A directory without the binary must be ignored.
	require.NoError(t, os.MkdirAll(filepath.Join(base, "9.0.0", "VPhone.bundle", "Contents", "MacOS"), 0755))
	t.Setenv("VPHONE_BUNDLE_DIR", base)

	assert.Equal(t, filepath.Join(base, "2.19.0", "VPhone.bundle", "Contents", "MacOS", "vphone-cli"), VPhoneCLIPath())
}

func TestIsVPhoneDeviceCachesHitsOnly(t *testing.T) {
	// No CLI anywhere: every lookup is false, and misses must not be cached.
	dir := t.TempDir()
	t.Setenv("VPHONE_BUNDLE_DIR", filepath.Join(dir, "missing"))
	t.Setenv("VPHONE_LIBRARY_ROOT", filepath.Join(dir, "machines"))
	clearVPhoneCaches(t)

	assert.False(t, IsVPhoneDevice("0000FE01-9F706D2A0802C953"))
	assert.False(t, IsVPhoneDevice("ffffffffffffffffffffffffffffffffffffffff"))
	_, cached := vphoneUDIDCache.Load(vphoneCacheKey("0000FE01-9F706D2A0802C953"))
	assert.False(t, cached, "a negative answer must not be pinned in the UDID cache")
}

// A UDID absent from one machine list must be re-resolved when the list grows:
// the machine may be created after the first query, and pinning false would
// misroute the vphone UDID to the WDA path forever.
func TestIsVPhoneDeviceRecognizesLaterMachines(t *testing.T) {
	clearVPhoneCaches(t)

	// The machine does not exist yet: the lookup misses.
	vphoneStubCLIWithList(t, `[{"name":"TestMachine","udid":"ffffffffffffffffffffffffffffffffffffffff"}]`)
	assert.False(t, IsVPhoneDevice("0000FE01-9F706D2A0802C953"))

	// The machine is created and the list refreshes; the same UDID must now be
	// recognized instead of staying pinned false.
	vphoneStubCLIWithList(t, `[{"name":"TestMachine","udid":"0000FE01-9F706D2A0802C953"}]`)
	vphoneMachineListMu.Lock()
	vphoneMachineListCache = nil
	vphoneMachineListMu.Unlock()
	assert.True(t, IsVPhoneDevice("0000FE01-9F706D2A0802C953"))
}

func TestVPhoneUninstallApp(t *testing.T) {
	server := newVPhoneTestServer(t, func(t *testing.T, req map[string]any) string {
		method := req["method"].(string)
		params := req["params"].(map[string]any)
		if method != "apps.uninstall" {
			t.Errorf("unexpected method %s", method)
			return `{"ok":false,"error":"unexpected"}` + "\n"
		}
		assert.Equal(t, "com.example.app", params["bundle_id"])
		assert.Equal(t, true, params["force"])
		return `{"ok":true}` + "\n"
	})
	vphoneStubCLI(t, "0000FE01-9F706D2A0802C953", server.socketPath)

	client, err := NewVPhoneClient("0000FE01-9F706D2A0802C953")
	require.NoError(t, err)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	require.NoError(t, client.UninstallApp(ctx, "com.example.app"))
}

func TestVPhoneInstallApp(t *testing.T) {
	ipa := filepath.Join(t.TempDir(), "app.ipa")
	require.NoError(t, os.WriteFile(ipa, []byte("PK\x03\x04"), 0644))

	var pushedPath string
	server := newVPhoneTestServer(t, func(t *testing.T, req map[string]any) string {
		if req["t"] == "push" {
			assert.Equal(t, ipa, req["local"])
			pushedPath, _ = req["path"].(string)
			assert.Contains(t, pushedPath, ".ipa")
			return `{"ok":true,"result":{"path":"/tmp/x.ipa","size":4}}` + "\n"
		}
		method := req["method"].(string)
		params := req["params"].(map[string]any)
		if method != "apps.install" {
			t.Errorf("unexpected method %s", method)
			return `{"ok":false,"error":"unexpected"}` + "\n"
		}
		assert.Equal(t, pushedPath, params["path"])
		return `{"ok":true}` + "\n"
	})
	vphoneStubCLI(t, "0000FE01-9F706D2A0802C953", server.socketPath)

	client, err := NewVPhoneClient("0000FE01-9F706D2A0802C953")
	require.NoError(t, err)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	require.NoError(t, client.InstallApp(ctx, ipa))
}

func TestVPhoneInstallAppWithProgressUsesHostAPI(t *testing.T) {
	payload := []byte("PK\x03\x04payload")
	ipa := filepath.Join(t.TempDir(), "app.ipa")
	require.NoError(t, os.WriteFile(ipa, payload, 0644))

	type uploadCapture struct {
		method string
		path   string
		mode   string
		auth   string
		body   []byte
	}
	captured := make(chan uploadCapture, 1)
	api := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		captured <- uploadCapture{
			method: r.Method,
			path:   r.URL.Query().Get("path"),
			mode:   r.URL.Query().Get("mode"),
			auth:   r.Header.Get("Authorization"),
			body:   body,
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"result":{"size":10}}`))
	}))
	defer api.Close()
	t.Setenv("VPHONE_API_URL", api.URL)
	t.Setenv("VPHONE_API_TOKEN", "test-token")

	var installedPath string
	server := newVPhoneTestServer(t, func(t *testing.T, req map[string]any) string {
		if req["t"] == "push" {
			t.Error("host API upload must not fall back to socket push")
			return `{"ok":false,"error":"unexpected push"}` + "\n"
		}
		assert.Equal(t, "apps.install", req["method"])
		installedPath, _ = req["params"].(map[string]any)["path"].(string)
		return `{"ok":true}` + "\n"
	})
	vphoneStubCLI(t, "0000FE01-9F706D2A0802C953", server.socketPath)

	client, err := NewVPhoneClient("0000FE01-9F706D2A0802C953")
	require.NoError(t, err)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	var lastSent, lastTotal int64
	require.NoError(t, client.InstallAppWithProgress(ctx, ipa, func(sent, total int64) {
		lastSent, lastTotal = sent, total
	}))
	assert.Equal(t, int64(len(payload)), lastSent)
	assert.Equal(t, int64(len(payload)), lastTotal)

	got := <-captured
	assert.Equal(t, http.MethodPut, got.method)
	assert.Equal(t, "644", got.mode)
	assert.Equal(t, "Bearer test-token", got.auth)
	assert.Equal(t, got.path, installedPath)
	assert.Equal(t, payload, got.body)
}

func TestVPhoneInstallAppWithProgressFallsBackToSocketPush(t *testing.T) {
	payload := []byte("PK\x03\x04payload")
	ipa := filepath.Join(t.TempDir(), "app.ipa")
	require.NoError(t, os.WriteFile(ipa, payload, 0644))

	// A listener that has been closed refuses the upload connection.
	dead, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	deadAddr := dead.Addr().String()
	require.NoError(t, dead.Close())
	t.Setenv("VPHONE_API_URL", "http://"+deadAddr)
	t.Setenv("VPHONE_API_TOKEN", "test-token")

	var pushedPath string
	server := newVPhoneTestServer(t, func(t *testing.T, req map[string]any) string {
		if req["t"] == "push" {
			assert.Equal(t, ipa, req["local"])
			pushedPath, _ = req["path"].(string)
			return `{"ok":true,"result":{"path":"/tmp/x.ipa","size":10}}` + "\n"
		}
		assert.Equal(t, "apps.install", req["method"])
		assert.Equal(t, pushedPath, req["params"].(map[string]any)["path"])
		return `{"ok":true}` + "\n"
	})
	vphoneStubCLI(t, "0000FE01-9F706D2A0802C953", server.socketPath)

	client, err := NewVPhoneClient("0000FE01-9F706D2A0802C953")
	require.NoError(t, err)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	var events [][2]int64
	require.NoError(t, client.InstallAppWithProgress(ctx, ipa, func(sent, total int64) {
		events = append(events, [2]int64{sent, total})
	}))
	// The push verb has no intermediate progress, but the completed upload
	// still lets the task move on to its finalizing stage.
	require.Len(t, events, 1)
	assert.Equal(t, [2]int64{int64(len(payload)), int64(len(payload))}, events[0])
	assert.NotEmpty(t, pushedPath)
}

func TestVPhoneInstallAppWithProgressFallsBackWhenHostAPIRejectsUpload(t *testing.T) {
	payload := []byte("PK\x03\x04payload")
	ipa := filepath.Join(t.TempDir(), "app.ipa")
	require.NoError(t, os.WriteFile(ipa, payload, 0644))

	for _, status := range []int{
		http.StatusUnauthorized,
		http.StatusForbidden,
		http.StatusNotFound,
		http.StatusMethodNotAllowed,
		http.StatusNotImplemented,
	} {
		t.Run(strconv.Itoa(status), func(t *testing.T) {
			api := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				_, _ = io.Copy(io.Discard, r.Body)
				http.Error(w, "upload rejected", status)
			}))
			defer api.Close()
			t.Setenv("VPHONE_API_URL", api.URL)
			t.Setenv("VPHONE_API_TOKEN", "test-token")

			var pushedPath string
			server := newVPhoneTestServer(t, func(t *testing.T, req map[string]any) string {
				if req["t"] == "push" {
					assert.Equal(t, ipa, req["local"])
					pushedPath, _ = req["path"].(string)
					return `{"ok":true,"result":{"path":"/tmp/x.ipa","size":10}}` + "\n"
				}
				assert.Equal(t, "apps.install", req["method"])
				assert.Equal(t, pushedPath, req["params"].(map[string]any)["path"])
				return `{"ok":true}` + "\n"
			})
			vphoneStubCLI(t, "0000FE01-9F706D2A0802C953", server.socketPath)
			clearVPhoneCaches(t)

			client, err := NewVPhoneClient("0000FE01-9F706D2A0802C953")
			require.NoError(t, err)
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()

			var events [][2]int64
			require.NoError(t, client.InstallAppWithProgress(ctx, ipa, func(sent, total int64) {
				events = append(events, [2]int64{sent, total})
			}))
			require.NotEmpty(t, events)
			assert.Equal(t, [2]int64{int64(len(payload)), int64(len(payload))}, events[len(events)-1])
			assert.NotEmpty(t, pushedPath)
		})
	}
}
