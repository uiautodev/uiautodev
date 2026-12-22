package webserver

import (
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"testing"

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
