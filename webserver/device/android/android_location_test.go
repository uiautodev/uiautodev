package android

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/uiautodev/uiautodev/webserver/device/internal/core"
)

func ptrFloat(v float64) *float64 { return &v }

func TestIsAndroidEmulatorSerial(t *testing.T) {
	assert.True(t, isAndroidEmulatorSerial("emulator-5554"))
	assert.False(t, isAndroidEmulatorSerial("R58M12345"))
	assert.False(t, isAndroidEmulatorSerial("192.168.1.2:5555"))
}

func TestAndroidGeoFixArgs(t *testing.T) {
	assert.Equal(t, []string{"geo", "fix", "121.4737", "31.2304"},
		androidGeoFixArgs(core.DeviceLocation{Latitude: 31.2304, Longitude: 121.4737}))
	assert.Equal(t, []string{"geo", "fix", "-122.4194", "37.7749", "12.5"},
		androidGeoFixArgs(core.DeviceLocation{Latitude: 37.7749, Longitude: -122.4194, Altitude: ptrFloat(12.5)}))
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
	require.NoError(t, device.SetLocation(core.DeviceLocation{Latitude: 31.2304, Longitude: 121.4737}))
	assert.Equal(t, "emulator-5554", gotSerial)
	assert.Equal(t, []string{"geo", "fix", "121.4737", "31.2304"}, gotArgs)

	err := device.ClearLocation()
	assert.ErrorIs(t, err, core.ErrLocationClearUnsupported)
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
	assert.ErrorIs(t, device.SetLocation(core.DeviceLocation{Latitude: 1, Longitude: 2}), core.ErrLocationUnsupported)
	assert.ErrorIs(t, device.ClearLocation(), core.ErrLocationUnsupported)
	assert.False(t, called)
}
