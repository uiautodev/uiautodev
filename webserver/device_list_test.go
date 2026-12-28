package webserver

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	"github.com/labstack/echo/v4"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/uiautodev/uiautodev/webserver/device"
)

func TestDevicesHandlerInvalidPlatform(t *testing.T) {
	e := echo.New()
	e.GET("/api/v1/devices", devicesHandler)

	rec := httptest.NewRecorder()
	e.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/v1/devices?platform=bogus", nil))
	assert.Equal(t, http.StatusBadRequest, rec.Code)
	assert.Contains(t, rec.Body.String(), `invalid platform filter \"bogus\": valid platforms are android, ios, harmony, demo, myt`)
}

func TestDeviceTypesForPlatform(t *testing.T) {
	types, ok := deviceTypesForPlatform("android")
	require.True(t, ok)
	assert.Equal(t, []device.DeviceType{device.Android, device.MyT}, types)

	types, ok = deviceTypesForPlatform("myt")
	require.True(t, ok)
	assert.Equal(t, []device.DeviceType{device.MyT}, types)

	types, ok = deviceTypesForPlatform("ios")
	require.True(t, ok)
	assert.Equal(t, []device.DeviceType{device.IOS}, types)

	_, ok = deviceTypesForPlatform("bogus")
	assert.False(t, ok)
}

type staticDeviceManager []string

func (m staticDeviceManager) ListSerials() ([]string, error) { return m, nil }

func TestBuildDeviceListClassifiesMyTUnderAndroid(t *testing.T) {
	defer resetLocalDeviceInfoCache()
	SetConfigFile(filepath.Join(t.TempDir(), "config.json"))
	defer SetConfigFile("")
	previousMaster := getActiveClusterMaster()
	setActiveClusterMaster(nil)
	defer setActiveClusterMaster(previousMaster)

	previousManager := deviceManagerForType
	deviceManagerForType = func(deviceType device.DeviceType) device.DeviceManager {
		switch deviceType {
		case device.Android:
			return staticDeviceManager{"SERIAL1"}
		case device.MyT:
			return staticDeviceManager{"192.168.10.200:cloud1"}
		default:
			return staticDeviceManager{}
		}
	}
	defer func() { deviceManagerForType = previousManager }()

	types, ok := deviceTypesForPlatform("android")
	require.True(t, ok)
	e := echo.New()
	c := e.NewContext(httptest.NewRequest(http.MethodGet, "/", nil), httptest.NewRecorder())
	devices, err := buildDeviceList(c, types)
	require.NoError(t, err)
	require.Len(t, devices, 2)
	assert.Equal(t, "android", devices[0].Platform)
	assert.Equal(t, device.DeviceKindPhysical, devices[0].DeviceType)
	assert.Equal(t, "a-SERIAL1", devices[0].ID)
	assert.Equal(t, "android", devices[1].Platform)
	assert.Equal(t, device.DeviceKindMyT, devices[1].DeviceType)
	assert.Equal(t, "m-192.168.10.200:cloud1", devices[1].ID)

	mytTypes, ok := deviceTypesForPlatform("myt")
	require.True(t, ok)
	mytDevices, err := buildDeviceList(c, mytTypes)
	require.NoError(t, err)
	require.Len(t, mytDevices, 1)
	assert.Equal(t, "android", mytDevices[0].Platform)
	assert.Equal(t, device.DeviceKindMyT, mytDevices[0].DeviceType)
	assert.Equal(t, "m-192.168.10.200:cloud1", mytDevices[0].ID)
}

// stubInfoDevice returns a fixed Info, standing in for a real platform device.
type stubInfoDevice struct {
	device.Device
	info device.DeviceInfo
}

func (d stubInfoDevice) Info() device.DeviceInfo { return d.info }

// stubLocalDevices points the list builder at fixed Android serials and a fake
// probe, returning a counter of probe calls.
func stubLocalDevices(t *testing.T, serials []string, probe func(id string) (device.DeviceInfo, error)) *atomic.Int32 {
	t.Helper()
	SetConfigFile(filepath.Join(t.TempDir(), "config.json"))
	previousMaster := getActiveClusterMaster()
	setActiveClusterMaster(nil)

	resetLocalDeviceInfoCache()
	previousManager := deviceManagerForType
	deviceManagerForType = func(deviceType device.DeviceType) device.DeviceManager {
		if deviceType == device.Android {
			return staticDeviceManager(serials)
		}
		return staticDeviceManager{}
	}
	previousProbe := newDeviceForInfo
	calls := &atomic.Int32{}
	newDeviceForInfo = func(id string) (*device.DeviceWrapper, error) {
		calls.Add(1)
		info, err := probe(id)
		if err != nil {
			return nil, err
		}
		return &device.DeviceWrapper{Device: stubInfoDevice{info: info}}, nil
	}
	t.Cleanup(func() {
		resetLocalDeviceInfoCache()
		newDeviceForInfo = previousProbe
		deviceManagerForType = previousManager
		SetConfigFile("")
		setActiveClusterMaster(previousMaster)
	})
	return calls
}

func buildAndroidDeviceList() ([]APIDevice, error) {
	types, ok := deviceTypesForPlatform("android")
	if !ok {
		return nil, fmt.Errorf("android platform filter not found")
	}
	e := echo.New()
	c := e.NewContext(httptest.NewRequest(http.MethodGet, "/", nil), httptest.NewRecorder())
	return buildDeviceList(c, types)
}

func listAndroidDevices(t *testing.T) []APIDevice {
	t.Helper()
	devices, err := buildAndroidDeviceList()
	require.NoError(t, err)
	return devices
}

func TestBuildDeviceListClassifiesNetworkAndroidCloudphone(t *testing.T) {
	calls := stubLocalDevices(t, []string{"192.168.10.9:5555"}, func(id string) (device.DeviceInfo, error) {
		return device.DeviceInfo{
			Platform:   "android",
			DeviceType: device.DeviceKindCloudphone,
			ID:         id,
			Props: map[string]any{
				"serial":   "192.168.10.9:5555",
				"emulator": false,
				"model":    "cloudphone",
			},
		}, nil
	})

	// The first list schedules the probe and keeps the request non-blocking.
	devices := listAndroidDevices(t)
	require.Len(t, devices, 1)
	assert.Equal(t, device.DeviceKind(""), devices[0].DeviceType)

	waitForLocalDeviceProbes()
	devices = listAndroidDevices(t)
	require.Len(t, devices, 1)
	assert.Equal(t, device.DeviceKindCloudphone, devices[0].DeviceType)
	assert.Equal(t, "cloudphone", devices[0].Props["model"])
	if _, ok := devices[0].Props["cloudphone"]; ok {
		t.Fatal("cloudphone must be reported as device_type, not as a prop")
	}
	assert.Equal(t, int32(1), calls.Load())

	// The stream rebuilds the list every few seconds: reuse the probe result.
	listAndroidDevices(t)
	assert.Equal(t, int32(1), calls.Load(), "a recent probe must be reused")
}

func TestBuildDeviceListLeavesKindUnknownWhenProbeFails(t *testing.T) {
	calls := stubLocalDevices(t, []string{"192.168.10.9:5555"}, func(string) (device.DeviceInfo, error) {
		return device.DeviceInfo{}, fmt.Errorf("device offline")
	})

	devices := listAndroidDevices(t)
	require.Len(t, devices, 1)
	assert.Equal(t, device.DeviceKind(""), devices[0].DeviceType, "an offline probe must not claim physical")
	assert.Equal(t, map[string]any{"serial": "192.168.10.9:5555"}, devices[0].Props)

	waitForLocalDeviceProbes()
	// A failed probe is cached too, so an offline device is not retried on
	// every list refresh.
	devices = listAndroidDevices(t)
	require.Len(t, devices, 1)
	assert.Equal(t, device.DeviceKind(""), devices[0].DeviceType)
	assert.Equal(t, map[string]any{"serial": "192.168.10.9:5555"}, devices[0].Props)
	assert.Equal(t, int32(1), calls.Load())
}

func TestBuildDeviceListDoesNotBlockOnSlowProbe(t *testing.T) {
	release := make(chan struct{})
	calls := stubLocalDevices(t, []string{"192.168.10.9:5555"}, func(id string) (device.DeviceInfo, error) {
		<-release
		return device.DeviceInfo{
			Platform:   "android",
			DeviceType: device.DeviceKindCloudphone,
			ID:         id,
			Props:      map[string]any{"serial": "192.168.10.9:5555"},
		}, nil
	})

	type listResult struct {
		devices []APIDevice
		err     error
	}
	for i := 0; i < 2; i++ {
		done := make(chan listResult, 1)
		go func() {
			devices, err := buildAndroidDeviceList()
			done <- listResult{devices: devices, err: err}
		}()
		select {
		case got := <-done:
			require.NoError(t, got.err)
			require.Len(t, got.devices, 1)
			assert.Equal(t, device.DeviceKind(""), got.devices[0].DeviceType)
		case <-time.After(time.Second):
			t.Fatal("device list blocked on a slow probe")
		}
	}
	require.Eventually(t, func() bool { return calls.Load() == 1 }, time.Second, 10*time.Millisecond)
	close(release)
	waitForLocalDeviceProbes()
	assert.Equal(t, int32(1), calls.Load(), "concurrent requests must share one probe")
}

func TestBuildDeviceListDoesNotProbeWiredAndroidDevices(t *testing.T) {
	calls := stubLocalDevices(t, []string{"R58M1234567"}, func(string) (device.DeviceInfo, error) {
		t.Error("USB devices must not be probed")
		return device.DeviceInfo{}, nil
	})

	devices := listAndroidDevices(t)
	require.Len(t, devices, 1)
	assert.Equal(t, device.DeviceKindPhysical, devices[0].DeviceType)
	assert.Equal(t, int32(0), calls.Load())
}

func TestRemoteDeviceMatchesTypes(t *testing.T) {
	assert.True(t, remoteDeviceMatchesTypes([]device.DeviceType{device.MyT}, "android", device.DeviceKindMyT))
	assert.False(t, remoteDeviceMatchesTypes([]device.DeviceType{device.MyT}, "android", device.DeviceKindEmulator))
	assert.True(t, remoteDeviceMatchesTypes([]device.DeviceType{device.Android, device.MyT}, "android", device.DeviceKindMyT))
	assert.True(t, remoteDeviceMatchesTypes([]device.DeviceType{device.Android}, "android", device.DeviceKindPhysical))
	assert.False(t, remoteDeviceMatchesTypes([]device.DeviceType{device.Android}, "android", device.DeviceKindMyT))
	assert.True(t, remoteDeviceMatchesTypes([]device.DeviceType{device.IOS}, "ios", device.DeviceKindVPhone))
}

func TestDevicesHandlerReturnsEmptyArrayWhenNoDevices(t *testing.T) {
	SetConfigFile(filepath.Join(t.TempDir(), "config.json"))
	defer SetConfigFile("")
	previousMaster := getActiveClusterMaster()
	setActiveClusterMaster(nil)
	defer setActiveClusterMaster(previousMaster)

	previousManager := deviceManagerForType
	deviceManagerForType = func(device.DeviceType) device.DeviceManager {
		return staticDeviceManager{}
	}
	defer func() { deviceManagerForType = previousManager }()

	e := echo.New()
	e.GET("/api/v1/devices", devicesHandler)
	rec := httptest.NewRecorder()
	e.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/v1/devices?platform=android", nil))
	require.Equal(t, http.StatusOK, rec.Code)
	assert.Contains(t, rec.Body.String(), `"data": []`)
}
