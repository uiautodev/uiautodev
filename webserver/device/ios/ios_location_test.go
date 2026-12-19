package ios

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/uiautodev/uiautodev/webserver/device/internal/core"
)

func TestFormatLocationPair(t *testing.T) {
	assert.Equal(t, "31.2304,121.4737", formatLocationPair(31.2304, 121.4737))
	assert.Equal(t, "-33.8688,151.2093", formatLocationPair(-33.8688, 151.2093))
}

func installFakeXcrun(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	logPath := filepath.Join(dir, "xcrun.log")
	script := "#!/bin/sh\nprintf '%s\\n' \"$@\" >> " + logPath + "\n"
	require.NoError(t, os.WriteFile(filepath.Join(dir, "xcrun"), []byte(script), 0755))
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
	return logPath
}

func TestSimulatorLocationCommands(t *testing.T) {
	if runtime.GOOS != "darwin" {
		t.Skip("simulator location commands are macOS only")
	}
	logPath := installFakeXcrun(t)

	udid := "AAAAAAAA-1111-2222-3333-444444444444"
	require.NoError(t, simulatorSetLocation(udid, core.DeviceLocation{Latitude: 31.2304, Longitude: 121.4737}))
	require.NoError(t, simulatorClearLocation(udid))

	data, err := os.ReadFile(logPath)
	require.NoError(t, err)
	assert.Equal(t, "simctl\nlocation\n"+udid+"\nset\n31.2304,121.4737\n"+
		"simctl\nlocation\n"+udid+"\nclear\n", string(data))
}

func TestIOSDeviceLocationDispatchSimulator(t *testing.T) {
	if runtime.GOOS != "darwin" {
		t.Skip("simulator location commands are macOS only")
	}
	logPath := installFakeXcrun(t)

	originalEnsure := ensureIOSWDAForLocation
	t.Cleanup(func() { ensureIOSWDAForLocation = originalEnsure })
	ensureCalls := 0
	ensureIOSWDAForLocation = func(*IOSDevice) error {
		ensureCalls++
		return errors.New("EnsureWDA must not run for simulators")
	}

	udid := "BBBBBBBB-1111-2222-3333-444444444444"
	device := &IOSDevice{udid: udid, simulator: true}
	require.NoError(t, device.SetLocation(core.DeviceLocation{Latitude: 31.2304, Longitude: 121.4737}))
	require.NoError(t, device.ClearLocation())
	assert.Equal(t, 0, ensureCalls)

	data, err := os.ReadFile(logPath)
	require.NoError(t, err)
	assert.Equal(t, "simctl\nlocation\n"+udid+"\nset\n31.2304,121.4737\n"+
		"simctl\nlocation\n"+udid+"\nclear\n", string(data))
}

func TestIOSDeviceLocationDispatchPhysical(t *testing.T) {
	var methods []string
	var bodies []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		methods = append(methods, r.Method)
		bodies = append(bodies, string(body))
		assert.Equal(t, "/wda/simulatedLocation", r.URL.Path)
		_, _ = w.Write([]byte(`{"value":null}`))
	}))
	defer srv.Close()

	originalEnsure := ensureIOSWDAForLocation
	t.Cleanup(func() { ensureIOSWDAForLocation = originalEnsure })
	ensureCalls := 0
	ensureIOSWDAForLocation = func(*IOSDevice) error {
		ensureCalls++
		return nil
	}

	device := &IOSDevice{
		udid:      "00008110-000A1C2E0A88801E",
		wdaClient: NewWDAClient(srv.URL),
	}
	altitude := 12.5
	require.NoError(t, device.SetLocation(core.DeviceLocation{Latitude: 31.2304, Longitude: 121.4737, Altitude: &altitude}))
	require.NoError(t, device.ClearLocation())
	assert.Equal(t, 2, ensureCalls)
	assert.Equal(t, []string{http.MethodPost, http.MethodDelete}, methods)

	var payload map[string]any
	require.NoError(t, json.Unmarshal([]byte(bodies[0]), &payload))
	assert.InDelta(t, 31.2304, payload["latitude"], 1e-9)
	assert.InDelta(t, 121.4737, payload["longitude"], 1e-9)
	assert.InDelta(t, 12.5, payload["altitude"], 1e-9)
}

func TestWDASimulatedLocation(t *testing.T) {
	var methods []string
	var bodies []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		methods = append(methods, r.Method)
		bodies = append(bodies, string(body))
		assert.Equal(t, "/wda/simulatedLocation", r.URL.Path)
		if r.Method == http.MethodPost {
			assert.Equal(t, "application/json", r.Header.Get("Content-Type"))
		}
		_, _ = w.Write([]byte(`{"value":null}`))
	}))
	defer srv.Close()

	client := NewWDAClient(srv.URL)
	altitude := 12.5
	require.NoError(t, client.SetLocation(core.DeviceLocation{Latitude: 31.2304, Longitude: 121.4737, Altitude: &altitude}))
	require.NoError(t, client.SetLocation(core.DeviceLocation{Latitude: 1, Longitude: 2}))
	require.NoError(t, client.ClearLocation())

	assert.Equal(t, []string{http.MethodPost, http.MethodPost, http.MethodDelete}, methods)
	var payload map[string]any
	require.NoError(t, json.Unmarshal([]byte(bodies[0]), &payload))
	assert.InDelta(t, 31.2304, payload["latitude"], 1e-9)
	assert.InDelta(t, 121.4737, payload["longitude"], 1e-9)
	assert.InDelta(t, 12.5, payload["altitude"], 1e-9)

	var withoutAltitude map[string]any
	require.NoError(t, json.Unmarshal([]byte(bodies[1]), &withoutAltitude))
	assert.NotContains(t, withoutAltitude, "altitude")
}

func TestWDASimulatedLocationError(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{"value":{"error":"invalid argument","message":"bad coordinate"}}`))
	}))
	defer srv.Close()

	client := NewWDAClient(srv.URL)
	err := client.SetLocation(core.DeviceLocation{Latitude: 1, Longitude: 2})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "bad coordinate")
}

func TestVPhoneSetLocation(t *testing.T) {
	clearVPhoneCaches(t)
	udid := "0000FE01-9F706D2A0802C953"
	var setParams map[string]any
	cleared := false
	server := newVPhoneTestServer(t, func(t *testing.T, req map[string]any) string {
		switch req["t"] {
		case "ping":
			return `{"ok":true}` + "\n"
		}
		switch req["method"] {
		case "location.set":
			setParams = req["params"].(map[string]any)
			return `{"ok":true,"result":{"simulating":true}}` + "\n"
		case "location.clear":
			cleared = true
			return `{"ok":true,"result":{"simulating":false}}` + "\n"
		}
		t.Errorf("unexpected request %v", req)
		return `{"ok":false,"error":"unexpected"}` + "\n"
	})
	vphoneStubCLI(t, udid, server.socketPath)

	device := &IOSDevice{udid: udid, vphone: true}
	altitude := 12.5
	require.NoError(t, device.SetLocation(core.DeviceLocation{Latitude: 31.2304, Longitude: 121.4737, Altitude: &altitude}))
	require.NotNil(t, setParams)
	assert.InDelta(t, 31.2304, setParams["latitude"], 1e-9)
	assert.InDelta(t, 121.4737, setParams["longitude"], 1e-9)
	assert.InDelta(t, 12.5, setParams["altitude"], 1e-9)

	require.NoError(t, device.ClearLocation())
	assert.True(t, cleared)
}
