package ios

import (
	"log/slog"
	"time"

	"github.com/danielpaulus/go-ios/ios"
)

const deviceWatchRetryDelay = 3 * time.Second

// WatchDevices follows the usbmuxd attach/detach stream and calls onChange
// whenever a device is attached or detached.
func WatchDevices(onChange func()) {
	for {
		readMessage, closeListener, err := ios.Listen()
		if err != nil {
			slog.Debug("ios device watcher failed to start", "error", err)
			time.Sleep(deviceWatchRetryDelay)
			continue
		}
		for {
			message, err := readMessage()
			if err != nil {
				break
			}
			if message.DeviceAttached() || message.DeviceDetached() {
				onChange()
			}
		}
		_ = closeListener()
		time.Sleep(deviceWatchRetryDelay)
	}
}
