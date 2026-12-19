package device

import "github.com/uiautodev/uiautodev/webserver/device/internal/core"

// StartDeviceWatcher starts the platform-native device watcher for one device
// type and calls onChange whenever a local device is attached or detached. The
// watcher runs for the lifetime of the process.
func StartDeviceWatcher(deviceType DeviceType, onChange func()) {
	go core.WatchPlatform(deviceType, onChange)
}
