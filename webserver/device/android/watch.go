package android

import (
	"log/slog"
	"time"

	"github.com/codeskyblue/go-adbkit/adb"
)

const deviceWatchRetryDelay = 3 * time.Second

// WatchDevices follows adb's `host:track-devices` stream and calls onChange
// whenever a device is attached or detached.
func WatchDevices(onChange func()) {
	for {
		client := getAdbClient()
		err := client.TrackDevicesWithCallback(func([]adb.DeviceInfo) {
			// A device may have reconnected with a different root state.
			clearShellUserStyleCache()
			onChange()
		})
		slog.Debug("android device watcher stopped", "error", err)
		time.Sleep(deviceWatchRetryDelay)
	}
}
