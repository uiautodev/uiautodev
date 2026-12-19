package core

import "fmt"

var platformRegistry = map[DeviceType]Platform{}

// RegisterPlatform installs the implementation for one platform. It is meant
// to be called by the composition package at startup.
func RegisterPlatform(deviceType DeviceType, platform Platform) {
	platformRegistry[deviceType] = platform
}

// NewPlatformDevice creates a device through the registered platform.
func NewPlatformDevice(deviceType DeviceType, serial string) (Device, error) {
	platform, ok := platformRegistry[deviceType]
	if !ok {
		return nil, fmt.Errorf("unknown device type: %s", deviceType)
	}
	return platform.NewDevice(serial)
}

// NewPlatformDeviceManager returns the platform's device manager.
func NewPlatformDeviceManager(deviceType DeviceType) DeviceManager {
	platform, ok := platformRegistry[deviceType]
	if !ok {
		return nil
	}
	return platform.NewDeviceManager()
}

// WatchPlatform starts the platform's device watcher.
func WatchPlatform(deviceType DeviceType, onChange func()) {
	platform, ok := platformRegistry[deviceType]
	if !ok {
		return
	}
	platform.WatchDevices(onChange)
}
