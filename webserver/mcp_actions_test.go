package webserver

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/uiautodev/uiautodev/webserver/device"
)

type stubSwipe struct {
	x1, y1, x2, y2 int
	durationMs     int
}

type stubLongPress struct {
	x, y       int
	durationMs int
}

// actionStubDevice backs the new device tools without a real device: gestures,
// text, clipboard and app management are recorded for assertions.
type actionStubDevice struct {
	device.Device
	taps        [][2]int
	swipes      []stubSwipe
	longPresses []stubLongPress
	inputs      []string
	clears      int
	keys        []device.KeyName
	clipboard   device.ClipboardContent
	installed   string
	uninstalled string
	extension   string
}

func newActionStubDevice() *actionStubDevice {
	return &actionStubDevice{extension: ".apk"}
}

func (d *actionStubDevice) Tap(x, y int) error {
	d.taps = append(d.taps, [2]int{x, y})
	return nil
}

func (d *actionStubDevice) LongPress(x, y, durationMs int) error {
	d.longPresses = append(d.longPresses, stubLongPress{x, y, durationMs})
	return nil
}

func (d *actionStubDevice) Swipe(x1, y1, x2, y2, durationMs int) error {
	d.swipes = append(d.swipes, stubSwipe{x1, y1, x2, y2, durationMs})
	return nil
}

func (d *actionStubDevice) InputText(text string) error {
	d.inputs = append(d.inputs, text)
	return nil
}

func (d *actionStubDevice) ClearText() error {
	d.clears++
	return nil
}

func (d *actionStubDevice) PressKey(key device.KeyName, _ device.MetaState) error {
	d.keys = append(d.keys, key)
	return nil
}

func (d *actionStubDevice) ReadClipboard() (device.ClipboardContent, error) {
	return d.clipboard, nil
}

func (d *actionStubDevice) WriteClipboard(content device.ClipboardContent) error {
	d.clipboard = content
	return nil
}

func (d *actionStubDevice) ListApps(device.AppScope) ([]string, error) { return nil, nil }
func (d *actionStubDevice) StartApp(string, string) (device.CurrentApp, error) {
	return device.CurrentApp{}, nil
}
func (d *actionStubDevice) StopApp(string) error { return nil }
func (d *actionStubDevice) CurrentApp() (device.CurrentApp, error) {
	return device.CurrentApp{}, nil
}
func (d *actionStubDevice) UninstallApp(appID string) error {
	d.uninstalled = appID
	return nil
}
func (d *actionStubDevice) PackageExtension() string { return d.extension }
func (d *actionStubDevice) InstallApp(localPath string) error {
	d.installed = localPath
	return nil
}

func TestMCPGestures(t *testing.T) {
	stub := newActionStubDevice()
	withMCPLocationDevice(t, stub)

	_, err := mcpDoubleTapHandler(context.Background(), newMCPLocationRequest(map[string]any{
		"device_id": "x-test", "x": 10.0, "y": 20.0,
	}))
	require.NoError(t, err)
	assert.Equal(t, [][2]int{{10, 20}, {10, 20}}, stub.taps)

	_, err = mcpLongPressHandler(context.Background(), newMCPLocationRequest(map[string]any{
		"device_id": "x-test", "x": 30.0, "y": 40.0, "durationMs": 750.0,
	}))
	require.NoError(t, err)
	require.Len(t, stub.longPresses, 1)
	assert.Equal(t, stubLongPress{30, 40, 750}, stub.longPresses[0])
	assert.Empty(t, stub.swipes)

	_, err = mcpDragHandler(context.Background(), newMCPLocationRequest(map[string]any{
		"device_id": "x-test", "x1": 1.0, "y1": 2.0, "x2": 3.0, "y2": 4.0, "durationMs": 400.0,
	}))
	require.NoError(t, err)
	require.Len(t, stub.swipes, 1)
	assert.Equal(t, stubSwipe{1, 2, 3, 4, 400}, stub.swipes[0])
}

func TestMCPFillTextAndSubmit(t *testing.T) {
	stub := newActionStubDevice()
	withMCPLocationDevice(t, stub)

	_, err := mcpFillTextHandler(context.Background(), newMCPLocationRequest(map[string]any{
		"device_id": "x-test", "text": "new value",
	}))
	require.NoError(t, err)
	assert.Equal(t, 1, stub.clears)
	assert.Equal(t, []string{"new value"}, stub.inputs)

	_, err = mcpInputTextHandler(context.Background(), newMCPLocationRequest(map[string]any{
		"device_id": "x-test", "text": "search", "submit": true,
	}))
	require.NoError(t, err)
	assert.Equal(t, []string{"new value", "search"}, stub.inputs)
	assert.Equal(t, []device.KeyName{device.KeyEnter}, stub.keys)
}

func TestMCPClipboard(t *testing.T) {
	stub := newActionStubDevice()
	stub.clipboard = device.ClipboardContent{Kind: device.ClipboardKindText, Text: "before"}
	withMCPLocationDevice(t, stub)

	result, err := mcpClipboardHandler(context.Background(), newMCPLocationRequest(map[string]any{
		"device_id": "x-test", "action": "read",
	}))
	require.NoError(t, err)
	data := mcpResultJSON(t, result)
	assert.Equal(t, "text", data["kind"])
	assert.Equal(t, "before", data["text"])

	_, err = mcpClipboardHandler(context.Background(), newMCPLocationRequest(map[string]any{
		"device_id": "x-test", "action": "write", "text": "after",
	}))
	require.NoError(t, err)
	assert.Equal(t, "after", stub.clipboard.Text)

	stub.clipboard = device.ClipboardContent{
		Kind:  device.ClipboardKindImage,
		Image: &device.ClipboardImage{Mime: "image/png", Data: "aGVsbG8="},
	}
	result, err = mcpClipboardHandler(context.Background(), newMCPLocationRequest(map[string]any{
		"device_id": "x-test", "action": "read",
	}))
	require.NoError(t, err)
	data = mcpResultJSON(t, result)
	assert.Equal(t, "image", data["kind"])
	assert.Equal(t, "image/png", data["mime"])
}

// stdioMCPContext is the context the stdio server passes to tool handlers; only
// this transport may use host paths.
func stdioMCPContext() context.Context {
	return context.WithValue(context.Background(), mcpIdentityContextKey{}, newMCPStdioIdentity())
}

func TestMCPAppInstallAndUninstall(t *testing.T) {
	stub := newActionStubDevice()
	withMCPLocationDevice(t, stub)

	dir := t.TempDir()
	pkg := filepath.Join(dir, "demo.apk")
	require.NoError(t, os.WriteFile(pkg, []byte("apk"), 0o600))

	result, err := mcpAppInstallHandler(stdioMCPContext(), newMCPLocationRequest(map[string]any{
		"device_id": "x-test", "path": pkg,
	}))
	require.NoError(t, err)
	assert.Equal(t, pkg, stub.installed)
	data := mcpResultJSON(t, result)
	assert.Equal(t, "demo.apk", data["app"])

	_, err = mcpAppUninstallHandler(context.Background(), newMCPLocationRequest(map[string]any{
		"device_id": "x-test", "app_id": "com.example.demo",
	}))
	require.NoError(t, err)
	assert.Equal(t, "com.example.demo", stub.uninstalled)

	wrong := filepath.Join(dir, "demo.ipa")
	require.NoError(t, os.WriteFile(wrong, []byte("ipa"), 0o600))
	_, err = mcpAppInstallHandler(stdioMCPContext(), newMCPLocationRequest(map[string]any{
		"device_id": "x-test", "path": wrong,
	}))
	require.ErrorContains(t, err, "must have the .apk extension")
}

func TestMCPAppInstallPathRequiresStdio(t *testing.T) {
	stub := newActionStubDevice()
	withMCPLocationDevice(t, stub)
	dir := t.TempDir()
	pkg := filepath.Join(dir, "demo.apk")
	require.NoError(t, os.WriteFile(pkg, []byte("apk"), 0o600))

	ctx := context.WithValue(context.Background(), mcpIdentityContextKey{}, &requestIdentity{Source: AuthSourceToken})
	_, err := mcpAppInstallHandler(ctx, newMCPLocationRequest(map[string]any{
		"device_id": "x-test", "path": pkg,
	}))
	require.ErrorContains(t, err, "only supported by the stdio MCP server")
	assert.Empty(t, stub.installed)
}

func TestMCPNewDeviceToolsRegistered(t *testing.T) {
	mcpServer, _ := buildMCPServer(false)
	tools := mcpServer.ListTools()
	for _, name := range []string{"double_tap", "long_press", "drag", "fill_text", "clipboard", "app_install", "app_uninstall", "batch_commands"} {
		_, ok := tools[name]
		assert.True(t, ok, "tool %q must be registered", name)
	}
	input := tools["input_text"]
	_, hasSubmit := input.Tool.InputSchema.Properties["submit"]
	assert.True(t, hasSubmit, "input_text exposes submit")
	install := tools["app_install"].Tool.InputSchema.Properties
	_, hasPath := install["path"]
	_, hasURL := install["url"]
	assert.True(t, hasPath, "app_install exposes path")
	assert.True(t, hasURL, "app_install exposes url")
}

func TestMCPAppInstallFromURL(t *testing.T) {
	stub := newActionStubDevice()
	withMCPLocationDevice(t, stub)

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Length", "3")
		_, _ = w.Write([]byte("apk"))
	}))
	t.Cleanup(server.Close)
	originalClient := appPackageHTTPClient
	appPackageHTTPClient = server.Client()
	t.Cleanup(func() { appPackageHTTPClient = originalClient })

	result, err := mcpAppInstallHandler(context.Background(), newMCPLocationRequest(map[string]any{
		"device_id": "x-test", "url": server.URL + "/download",
	}))
	require.NoError(t, err)
	data := mcpResultJSON(t, result)
	assert.Equal(t, "download.apk", data["app"])
	require.NotEmpty(t, stub.installed)
	assert.Equal(t, ".apk", filepath.Ext(stub.installed))
	// The downloaded package is temporary and removed after the install.
	_, statErr := os.Stat(stub.installed)
	assert.True(t, os.IsNotExist(statErr), "downloaded package should be removed, err=%v", statErr)

	_, err = mcpAppInstallHandler(context.Background(), newMCPLocationRequest(map[string]any{
		"device_id": "x-test", "path": "/tmp/demo.apk", "url": server.URL + "/demo.apk",
	}))
	require.ErrorContains(t, err, "exactly one of path or url")

	_, err = mcpAppInstallHandler(context.Background(), newMCPLocationRequest(map[string]any{
		"device_id": "x-test",
	}))
	require.ErrorContains(t, err, "exactly one of path or url")
}
