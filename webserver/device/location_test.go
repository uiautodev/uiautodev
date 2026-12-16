package device

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"math"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestDeviceLocationValidate(t *testing.T) {
	validAltitude := 10.0
	tests := []struct {
		name     string
		location DeviceLocation
		wantErr  string
	}{
		{name: "zero", location: DeviceLocation{}},
		{name: "bounds", location: DeviceLocation{Latitude: -90, Longitude: 180}},
		{name: "altitude", location: DeviceLocation{Latitude: 31.2, Longitude: 121.4, Altitude: &validAltitude}},
		{name: "lat nan", location: DeviceLocation{Latitude: math.NaN()}, wantErr: "latitude"},
		{name: "lat inf", location: DeviceLocation{Latitude: math.Inf(1)}, wantErr: "latitude"},
		{name: "lat high", location: DeviceLocation{Latitude: 90.5}, wantErr: "between -90 and 90"},
		{name: "lat low", location: DeviceLocation{Latitude: -90.5}, wantErr: "between -90 and 90"},
		{name: "lon nan", location: DeviceLocation{Longitude: math.NaN()}, wantErr: "longitude"},
		{name: "lon inf", location: DeviceLocation{Longitude: math.Inf(-1)}, wantErr: "longitude"},
		{name: "lon high", location: DeviceLocation{Longitude: 180.5}, wantErr: "between -180 and 180"},
		{name: "lon low", location: DeviceLocation{Longitude: -180.5}, wantErr: "between -180 and 180"},
		{name: "altitude nan", location: DeviceLocation{Altitude: ptrFloat(math.NaN())}, wantErr: "altitude"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := tt.location.Validate()
			if tt.wantErr == "" {
				require.NoError(t, err)
				return
			}
			require.Error(t, err)
			assert.Contains(t, err.Error(), tt.wantErr)
		})
	}
}

func ptrFloat(v float64) *float64 { return &v }

func TestIsAndroidEmulatorSerial(t *testing.T) {
	assert.True(t, isAndroidEmulatorSerial("emulator-5554"))
	assert.False(t, isAndroidEmulatorSerial("R58M12345"))
	assert.False(t, isAndroidEmulatorSerial("192.168.1.2:5555"))
}

func TestAndroidGeoFixArgs(t *testing.T) {
	assert.Equal(t, []string{"geo", "fix", "121.4737", "31.2304"},
		androidGeoFixArgs(DeviceLocation{Latitude: 31.2304, Longitude: 121.4737}))
	assert.Equal(t, []string{"geo", "fix", "-122.4194", "37.7749", "12.5"},
		androidGeoFixArgs(DeviceLocation{Latitude: 37.7749, Longitude: -122.4194, Altitude: ptrFloat(12.5)}))
}

func TestAndroidSetLocation(t *testing.T) {
	original := runAdbEmuCommand
	t.Cleanup(func() { runAdbEmuCommand = original })

	var gotSerial string
	var gotArgs []string
	runAdbEmuCommand = func(ctx context.Context, serial string, args ...string) (string, error) {
		gotSerial = serial
		gotArgs = append([]string(nil), args...)
		return "OK", nil
	}

	device := &AndroidDevice{serial: "emulator-5554"}
	require.NoError(t, device.SetLocation(DeviceLocation{Latitude: 31.2304, Longitude: 121.4737}))
	assert.Equal(t, "emulator-5554", gotSerial)
	assert.Equal(t, []string{"geo", "fix", "121.4737", "31.2304"}, gotArgs)

	err := device.ClearLocation()
	assert.ErrorIs(t, err, ErrLocationClearUnsupported)
}

func TestAndroidSetLocationRejectsPhysicalDevice(t *testing.T) {
	original := runAdbEmuCommand
	t.Cleanup(func() { runAdbEmuCommand = original })
	called := false
	runAdbEmuCommand = func(ctx context.Context, serial string, args ...string) (string, error) {
		called = true
		return "", nil
	}

	device := &AndroidDevice{serial: "R58M12345"}
	assert.ErrorIs(t, device.SetLocation(DeviceLocation{Latitude: 1, Longitude: 2}), ErrLocationUnsupported)
	assert.ErrorIs(t, device.ClearLocation(), ErrLocationUnsupported)
	assert.False(t, called)
}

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
	require.NoError(t, simulatorSetLocation(udid, DeviceLocation{Latitude: 31.2304, Longitude: 121.4737}))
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
	require.NoError(t, device.SetLocation(DeviceLocation{Latitude: 31.2304, Longitude: 121.4737}))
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
	require.NoError(t, device.SetLocation(DeviceLocation{Latitude: 31.2304, Longitude: 121.4737, Altitude: &altitude}))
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
	require.NoError(t, client.SetLocation(DeviceLocation{Latitude: 31.2304, Longitude: 121.4737, Altitude: &altitude}))
	require.NoError(t, client.SetLocation(DeviceLocation{Latitude: 1, Longitude: 2}))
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
	err := client.SetLocation(DeviceLocation{Latitude: 1, Longitude: 2})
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
	require.NoError(t, device.SetLocation(DeviceLocation{Latitude: 31.2304, Longitude: 121.4737, Altitude: &altitude}))
	require.NotNil(t, setParams)
	assert.InDelta(t, 31.2304, setParams["latitude"], 1e-9)
	assert.InDelta(t, 121.4737, setParams["longitude"], 1e-9)
	assert.InDelta(t, 12.5, setParams["altitude"], 1e-9)

	require.NoError(t, device.ClearLocation())
	assert.True(t, cleared)
}
