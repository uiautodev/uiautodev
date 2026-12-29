package emulator

import (
	"context"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const simctlDevicesJSON = `{
  "devices": {
    "com.apple.CoreSimulator.SimRuntime.iOS-17-5": [
      {"udid": "AAAAAAAA-1111-2222-3333-444444444444", "name": "iPhone 15", "state": "Shutdown", "isAvailable": true,
       "deviceTypeIdentifier": "com.apple.CoreSimulator.SimDeviceType.iPhone-15"},
      {"udid": "BBBBBBBB-1111-2222-3333-444444444444", "name": "Old iPad", "state": "Booted", "isAvailable": false}
    ],
    "com.apple.CoreSimulator.SimRuntime.iOS-18-3": [
      {"udid": "CCCCCCCC-1111-2222-3333-444444444444", "name": "iPhone 16 Pro", "state": "Booted", "isAvailable": true,
       "deviceTypeIdentifier": "com.apple.CoreSimulator.SimDeviceType.iPhone-16-Pro"}
    ],
    "com.apple.CoreSimulator.SimRuntime.watchOS-11-0": [
      {"udid": "DDDDDDDD-1111-2222-3333-444444444444", "name": "Apple Watch Series 11", "state": "Booted", "isAvailable": true,
       "deviceTypeIdentifier": "com.apple.CoreSimulator.SimDeviceType.Apple-Watch-Series-11"}
    ]
  }
}`

const simctlRuntimesJSON = `{
  "runtimes": [
    {"identifier": "com.apple.CoreSimulator.SimRuntime.iOS-18-3", "name": "iOS 18.3", "version": "18.3", "platform": "iOS", "isAvailable": true},
    {"identifier": "com.apple.CoreSimulator.SimRuntime.iOS-17-5", "name": "iOS 17.5", "version": "17.5", "platform": "iOS", "isAvailable": true},
    {"identifier": "com.apple.CoreSimulator.SimRuntime.watchOS-11-0", "name": "watchOS 11.0", "version": "11.0", "platform": "watchOS", "isAvailable": true}
  ]
}`

const simctlDeviceTypesJSON = `{
  "devicetypes": [
    {"identifier": "com.apple.CoreSimulator.SimDeviceType.iPad-Pro", "name": "iPad Pro", "productFamily": "iPad"},
    {"identifier": "com.apple.CoreSimulator.SimDeviceType.iPhone-15", "name": "iPhone 15", "productFamily": "iPhone"},
    {"identifier": "com.apple.CoreSimulator.SimDeviceType.iPhone-16-Pro", "name": "iPhone 16 Pro", "productFamily": "iPhone"},
    {"identifier": "com.apple.CoreSimulator.SimDeviceType.Apple-Watch-Series-11", "name": "Apple Watch Series 11", "productFamily": "Apple Watch"},
    {"identifier": "com.apple.CoreSimulator.SimDeviceType.Apple-TV-4K", "name": "Apple TV 4K", "productFamily": "Apple TV"},
    {"identifier": "com.apple.CoreSimulator.SimDeviceType.Apple-Vision-Pro", "name": "Apple Vision Pro", "productFamily": "Apple Vision"}
  ]
}`

// iosTestEnv fakes xcrun simctl and restores the hooks afterwards. The tests
// exercise the macOS simctl path regardless of the host OS CI runs on.
func iosTestEnv(t *testing.T) Config {
	t.Helper()
	testEnv(t)
	origGoos := goos
	goos = "darwin"
	t.Cleanup(func() { goos = origGoos })
	simctl := filepath.Join(t.TempDir(), "xcrun")
	writeFileExecutable(t, simctl)
	booted := map[string]bool{}
	deleted := map[string]bool{}
	orig := runCommandHook
	runCommandHook = func(ctx context.Context, name string, args []string, env []string, stdin string) ([]byte, error) {
		if len(args) < 2 || !strings.EqualFold(args[0], "simctl") {
			return []byte{}, nil
		}
		switch args[1] {
		case "list":
			switch args[2] {
			case "devices":
				return []byte(simctlDevicesJSON), nil
			case "runtimes":
				return []byte(simctlRuntimesJSON), nil
			case "devicetypes":
				return []byte(simctlDeviceTypesJSON), nil
			}
		case "create":
			return []byte("EEEEEEEE-1111-2222-3333-444444444444\n"), nil
		case "boot":
			booted[args[2]] = true
			return []byte{}, nil
		case "shutdown":
			delete(booted, args[2])
			return []byte{}, nil
		case "delete":
			deleted[args[2]] = true
			return []byte{}, nil
		}
		return []byte{}, nil
	}
	t.Cleanup(func() { runCommandHook = orig })
	cfg := Config{IOSSimctl: simctl}
	return cfg
}

func TestListIOS(t *testing.T) {
	cfg := iosTestEnv(t)
	list, err := listIOS(cfg)
	require.NoError(t, err)
	require.Len(t, list.Emulators, 2)

	shutdown := list.Emulators[0]
	assert.False(t, shutdown.Running)
	assert.Equal(t, StateStopped, shutdown.State)
	assert.Equal(t, "iPhone 15", shutdown.Device)
	assert.Equal(t, "iOS 17.5", shutdown.Runtime)

	booted := list.Emulators[1]
	assert.Equal(t, IOSID("CCCCCCCC-1111-2222-3333-444444444444"), booted.ID)
	assert.True(t, booted.Running)
	assert.Equal(t, StateRunning, booted.State)
	assert.Equal(t, IOSID("CCCCCCCC-1111-2222-3333-444444444444"), booted.DeviceID)
	assert.Equal(t, "iPhone 16 Pro", booted.Device)
	assert.Equal(t, "iOS 18.3", booted.Runtime)

	// Unavailable simulators and non-iOS runtimes (watchOS/tvOS) never show up.
	for _, emu := range list.Emulators {
		assert.NotEqual(t, "Old iPad", emu.Name)
		assert.NotEqual(t, "Apple Watch Series 11", emu.Name)
	}

	// Runtimes are sorted newest first and limited to iOS.
	require.Len(t, list.Runtimes, 2)
	assert.Equal(t, "com.apple.CoreSimulator.SimRuntime.iOS-18-3", list.Runtimes[0].Identifier)
	assert.Equal(t, "com.apple.CoreSimulator.SimRuntime.iOS-17-5", list.Runtimes[1].Identifier)

	// iPhone device types come first, sorted by name; non-iOS product families
	// (Watch, TV, Vision) are filtered out because only iOS runtimes are offered.
	require.Len(t, list.DeviceTypes, 3)
	assert.Equal(t, "com.apple.CoreSimulator.SimDeviceType.iPhone-15", list.DeviceTypes[0].Identifier)
	assert.Equal(t, "com.apple.CoreSimulator.SimDeviceType.iPhone-16-Pro", list.DeviceTypes[1].Identifier)
	assert.Equal(t, "com.apple.CoreSimulator.SimDeviceType.iPad-Pro", list.DeviceTypes[2].Identifier)
}

func TestCreateIOSUsesDefaults(t *testing.T) {
	cfg := iosTestEnv(t)
	var captured []string
	orig := runCommandHook
	runCommandHook = func(ctx context.Context, name string, args []string, env []string, stdin string) ([]byte, error) {
		if len(args) >= 2 && strings.EqualFold(args[0], "simctl") && args[1] == "create" {
			captured = args
			return []byte("EEEEEEEE-1111-2222-3333-444444444444\n"), nil
		}
		return orig(ctx, name, args, env, stdin)
	}
	t.Cleanup(func() { runCommandHook = orig })

	created, err := createIOS(cfg, CreateRequest{Platform: string(PlatformIOS), Name: "Fresh_iPhone"})
	require.NoError(t, err)
	assert.Equal(t, IOSID("EEEEEEEE-1111-2222-3333-444444444444"), created.ID)
	assert.Equal(t, "Fresh_iPhone", created.Name)
	assert.Equal(t, StateStopped, created.State)
	// Defaults: the first iPhone device type and the newest iOS runtime.
	assert.Equal(t, []string{"simctl", "create", "Fresh_iPhone", "com.apple.CoreSimulator.SimDeviceType.iPhone-15", "com.apple.CoreSimulator.SimRuntime.iOS-18-3"}, captured)

	var conflictErr *ConflictError
	_, err = Create(cfg, CreateRequest{Platform: string(PlatformIOS), Name: "iPhone 16 Pro"})
	assert.ErrorAs(t, err, &conflictErr)

	var validationErr *ValidationError
	_, err = Create(cfg, CreateRequest{Platform: string(PlatformIOS), Name: "with/slash"})
	assert.ErrorAs(t, err, &validationErr)

	// Unknown device types and runtimes, including non-iOS device families, are
	// rejected as 400 instead of being passed to simctl create.
	_, err = Create(cfg, CreateRequest{
		Platform: string(PlatformIOS),
		Name:     "Unknown_Device",
		Device:   "com.apple.CoreSimulator.SimDeviceType.Apple-Watch-Series-11",
	})
	assert.ErrorAs(t, err, &validationErr)
	_, err = Create(cfg, CreateRequest{
		Platform: string(PlatformIOS),
		Name:     "Unknown_Device_Name",
		Device:   "No Such iPhone",
	})
	assert.ErrorAs(t, err, &validationErr)
	_, err = Create(cfg, CreateRequest{
		Platform: string(PlatformIOS),
		Name:     "Unknown_Runtime",
		Runtime:  "com.apple.CoreSimulator.SimRuntime.watchOS-11-0",
	})
	assert.ErrorAs(t, err, &validationErr)
}

func TestStartStopDeleteIOSLifecycle(t *testing.T) {
	cfg := iosTestEnv(t)
	udid := "CCCCCCCC-1111-2222-3333-444444444444"
	id := IOSID(udid)

	started, err := startIOS(cfg, udid)
	require.NoError(t, err)
	assert.True(t, started.Running)
	assert.Equal(t, id, started.DeviceID)

	stopped, err := stopIOS(cfg, udid)
	require.NoError(t, err)
	assert.False(t, stopped.Running)
	assert.Empty(t, stopped.DeviceID)

	require.NoError(t, Delete(cfg, id))

	var notFoundErr *NotFoundError
	_, err = findIOS(cfg, "99999999-1111-2222-3333-444444444444")
	assert.ErrorAs(t, err, &notFoundErr)
}

func TestIOSSupportedOnOtherPlatforms(t *testing.T) {
	origGoos := goos
	goos = "linux"
	t.Cleanup(func() { goos = origGoos })
	var validationErr *ValidationError
	list, listErr := listIOS(Config{})
	assert.ErrorAs(t, listErr, &validationErr)
	assert.Empty(t, list.Emulators)
}
