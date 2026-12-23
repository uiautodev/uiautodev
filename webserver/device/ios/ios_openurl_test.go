package ios

import (
	"context"
	"os"
	"runtime"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/uiautodev/uiautodev/webserver/device/internal/core"
)

func TestSimulatorOpenURLCommand(t *testing.T) {
	if runtime.GOOS != "darwin" {
		t.Skip("simulator openurl commands are macOS only")
	}
	logPath := installFakeXcrun(t)

	udid := "AAAAAAAA-1111-2222-3333-444444444444"
	rawURL := "https://example.com/path?a=1&b=2"
	require.NoError(t, simulatorOpenURL(udid, rawURL))

	data, err := os.ReadFile(logPath)
	require.NoError(t, err)
	assert.Equal(t, "simctl\nopenurl\n"+udid+"\n"+rawURL+"\n", string(data))
}

func TestIOSDeviceOpenURLDispatchSimulator(t *testing.T) {
	if runtime.GOOS != "darwin" {
		t.Skip("simulator openurl commands are macOS only")
	}
	logPath := installFakeXcrun(t)

	udid := "BBBBBBBB-1111-2222-3333-444444444444"
	rawURL := "https://example.com/path?a=1&b=2"
	device := &IOSDevice{udid: udid, simulator: true}
	require.NoError(t, device.OpenURL(rawURL))

	data, err := os.ReadFile(logPath)
	require.NoError(t, err)
	assert.Equal(t, "simctl\nopenurl\n"+udid+"\n"+rawURL+"\n", string(data))
}

func TestIOSDeviceOpenURLPhysicalUnsupported(t *testing.T) {
	device := &IOSDevice{udid: "00008110-000A1C2E0A8880AA"}
	err := device.OpenURL("https://example.com")
	require.ErrorIs(t, err, core.ErrOpenURLUnsupported)
}

func TestIOSDeviceOpenURLRejectsInvalidURL(t *testing.T) {
	device := &IOSDevice{udid: "00008110-000A1C2E0A8880AA"}
	for _, raw := range []string{"", "  ", "ftp://example.com", "javascript:alert(1)", "https:///no-host"} {
		err := device.OpenURL(raw)
		require.Error(t, err, raw)
		assert.NotErrorIs(t, err, core.ErrOpenURLUnsupported)
	}
}

func TestVPhoneClientOpenURL(t *testing.T) {
	var gotMethod string
	var gotParams map[string]any
	server := newVPhoneTestServer(t, func(t *testing.T, req map[string]any) string {
		assert.Equal(t, "rpc", req["t"])
		gotMethod, _ = req["method"].(string)
		gotParams, _ = req["params"].(map[string]any)
		return `{"ok":true}` + "\n"
	})
	udid := "0000FE01-9F706D2A0802C953"
	vphoneStubCLI(t, udid, server.socketPath)

	client, err := NewVPhoneClient(udid)
	require.NoError(t, err)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	rawURL := "https://example.com/a?x=1&y=2"
	require.NoError(t, client.OpenURL(ctx, rawURL))
	assert.Equal(t, "apps.open_url", gotMethod)
	assert.Equal(t, map[string]any{"url": rawURL}, gotParams)
}

func TestVPhoneClientOpenURLFailure(t *testing.T) {
	server := newVPhoneTestServer(t, func(t *testing.T, req map[string]any) string {
		assert.Equal(t, "apps.open_url", req["method"])
		return `{"ok":false,"error":"unknown method"}` + "\n"
	})
	udid := "0000FE01-9F706D2A0802C953"
	vphoneStubCLI(t, udid, server.socketPath)

	client, err := NewVPhoneClient(udid)
	require.NoError(t, err)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	err = client.OpenURL(ctx, "https://example.com")
	require.Error(t, err)
	assert.Contains(t, err.Error(), "apps.open_url")
	assert.Contains(t, err.Error(), "unknown method")
}

func TestVPhoneDeviceOpenURL(t *testing.T) {
	var gotURL string
	server := newVPhoneTestServer(t, func(t *testing.T, req map[string]any) string {
		assert.Equal(t, "rpc", req["t"])
		assert.Equal(t, "apps.open_url", req["method"])
		params := req["params"].(map[string]any)
		gotURL, _ = params["url"].(string)
		assert.Len(t, params, 1, "vphone open_url only sends url")
		return `{"ok":true}` + "\n"
	})
	udid := "0000FE01-9F706D2A0802C953"
	vphoneStubCLI(t, udid, server.socketPath)

	device := NewVPhoneDevice(udid)
	require.NoError(t, device.OpenURL("https://example.com/path"))
	assert.Equal(t, "https://example.com/path", gotURL)
}

func TestVPhoneDeviceOpenURLPropagatesFailure(t *testing.T) {
	server := newVPhoneTestServer(t, func(t *testing.T, req map[string]any) string {
		return `{"ok":false,"error":"vphoned too old"}` + "\n"
	})
	udid := "0000FE01-9F706D2A0802C953"
	vphoneStubCLI(t, udid, server.socketPath)

	device := NewVPhoneDevice(udid)
	err := device.OpenURL("https://example.com")
	require.Error(t, err)
	assert.Contains(t, err.Error(), "vphoned too old")
}
