package device

import (
	"context"
	"encoding/json"
	"net"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// vphoneTestServer answers machine-socket requests like vphoned does: one
// JSON request line in, one JSON reply line out.
type vphoneTestServer struct {
	socketPath string
	listener   net.Listener
	// handler builds the reply line for one request.
	handler func(t *testing.T, req map[string]any) string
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
	err = client.PressKey(ctx, "caps_lock", MetaNone)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "unsupported key")
}

func TestVPhonePressKeyMapping(t *testing.T) {
	var hidKeys []string
	var buttons []string
	server := newVPhoneTestServer(t, func(t *testing.T, req map[string]any) string {
		if req["t"] == "key" {
			assert.Equal(t, false, req["screen"], "key must not attach a preview screenshot")
			hidKeys = append(hidKeys, req["name"].(string))
			return `{"ok":true}` + "\n"
		}
		assert.Equal(t, "input.button", req["method"])
		buttons = append(buttons, req["params"].(map[string]any)["name"].(string))
		return `{"ok":true,"result":{"button":"volume-up"}}` + "\n"
	})
	vphoneStubCLI(t, "0000FE01-9F706D2A0802C953", server.socketPath)

	client, err := NewVPhoneClient("0000FE01-9F706D2A0802C953")
	require.NoError(t, err)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	// Home and power are socket HID keys.
	require.NoError(t, client.PressKey(ctx, KeyHome, MetaNone))
	require.NoError(t, client.PressKey(ctx, KeyPower, MetaNone))
	// Volume goes through vphoned's input.button; the socket's volup/voldown
	// names do not reach the guest audio route.
	require.NoError(t, client.PressKey(ctx, KeyVolumeUp, MetaNone))
	require.NoError(t, client.PressKey(ctx, KeyVolumeDown, MetaNone))
	// Hardware buttons do not take modifiers.
	require.Error(t, client.PressKey(ctx, KeyVolumeUp, MetaCtrl))
	// Backspace is a keyboard key mapped to vphoned's delete.
	require.NoError(t, client.PressKey(ctx, KeyBackspace, MetaNone))
	// Single letters pass through, and modifiers combine into the key name.
	require.NoError(t, client.PressKey(ctx, KeyName("a"), MetaMeta|MetaShift))
	require.NoError(t, client.PressKey(ctx, KeyEnter, MetaCtrl))
	// Digits have no vphoned key name.
	require.Error(t, client.PressKey(ctx, KeyName("5"), MetaNone))
	assert.Equal(t, []string{"home", "power", "delete", "shift+cmd+a", "ctrl+return"}, hidKeys)
	assert.Equal(t, []string{"volume-up", "volume-down"}, buttons)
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
		return `{"ok":true,"result":{"truncated":false,"elements":[` +
			`{"label":"Settings","role":"button","identifier":"btn-1","enabled":true,"clickable":true,"frame":{"x":16,"y":100,"width":133,"height":40}},` +
			`{"label":"","role":"element","enabled":true,"frame":null}]}}` + "\n"
	})
	vphoneStubCLI(t, "0000FE01-9F706D2A0802C953", server.socketPath)

	client, err := NewVPhoneClient("0000FE01-9F706D2A0802C953")
	require.NoError(t, err)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	root, err := client.UITree(ctx, 0)
	require.NoError(t, err)
	assert.Equal(t, defaultRootTagName, root.TagName)
	require.Len(t, root.Children, 1)
	child := root.Children[0]
	assert.Equal(t, "button", child.TagName)
	assert.Equal(t, "Settings", child.Props["label"])
	assert.Equal(t, "btn-1", child.Props["rawIdentifier"])
	assert.Equal(t, "1", child.Props["enabled"])
	assert.Equal(t, 16, child.Rect.X)
	// The root frame unions the children.
	assert.Equal(t, 16+133, root.Rect.Width)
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

func TestIsVPhoneDeviceCaches(t *testing.T) {
	// No CLI anywhere: every lookup is false and cached.
	dir := t.TempDir()
	t.Setenv("VPHONE_BUNDLE_DIR", filepath.Join(dir, "missing"))
	t.Setenv("VPHONE_LIBRARY_ROOT", filepath.Join(dir, "machines"))
	vphoneUDIDCache.Range(func(key, _ any) bool {
		vphoneUDIDCache.Delete(key)
		return true
	})
	t.Cleanup(func() {
		vphoneUDIDCache.Range(func(key, _ any) bool {
			vphoneUDIDCache.Delete(key)
			return true
		})
	})

	assert.False(t, IsVPhoneDevice("0000FE01-9F706D2A0802C953"))
	assert.False(t, IsVPhoneDevice("ffffffffffffffffffffffffffffffffffffffff"))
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
	require.NoError(t, client.InstallApp(ctx, ipa, nil))
}
