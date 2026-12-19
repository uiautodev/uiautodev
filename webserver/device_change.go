package webserver

import (
	"sync"

	"github.com/uiautodev/uiautodev/webserver/device"
)

// startDeviceWatcher is a variable so tests can avoid talking to real
// platform tools.
var startDeviceWatcher = device.StartDeviceWatcher

var (
	deviceChangeMu       sync.Mutex
	deviceChangeSubs     = map[string]map[chan struct{}]struct{}{}
	deviceWatcherStarted = map[string]bool{}
)

// notifyDeviceChange wakes the device list streams that include the device
// type so they re-read and push the new list. Streams without that type are
// not touched.
func notifyDeviceChange(deviceType string) {
	deviceChangeMu.Lock()
	defer deviceChangeMu.Unlock()
	for subscriber := range deviceChangeSubs[deviceType] {
		select {
		case subscriber <- struct{}{}:
		default:
		}
	}
}

// subscribeDeviceChanges registers one stream for local device change events
// of every given device type. Each platform watcher is started lazily on the
// first subscription.
func subscribeDeviceChanges(deviceTypes []device.DeviceType) (<-chan struct{}, func()) {
	changes := make(chan struct{}, 1)
	deviceChangeMu.Lock()
	for _, deviceType := range deviceTypes {
		key := deviceType.String()
		if !deviceWatcherStarted[key] && deviceType != device.Demo {
			deviceWatcherStarted[key] = true
			watched := deviceType
			startDeviceWatcher(watched, func() {
				notifyDeviceChange(watched.String())
			})
		}
		if deviceChangeSubs[key] == nil {
			deviceChangeSubs[key] = map[chan struct{}]struct{}{}
		}
		deviceChangeSubs[key][changes] = struct{}{}
	}
	deviceChangeMu.Unlock()

	return changes, func() {
		deviceChangeMu.Lock()
		for _, deviceType := range deviceTypes {
			key := deviceType.String()
			delete(deviceChangeSubs[key], changes)
			if len(deviceChangeSubs[key]) == 0 {
				delete(deviceChangeSubs, key)
			}
		}
		deviceChangeMu.Unlock()
	}
}
