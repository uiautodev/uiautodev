package harmony

import (
	"context"
	"log/slog"
	"time"
)

const deviceWatchRetryDelay = 3 * time.Second

// WatchDevices follows the hdc target tracker and calls onChange whenever
// targets are added or removed.
func WatchDevices(onChange func()) {
	for {
		tracker, err := getHdcClient().TrackTargets(context.Background())
		if err != nil {
			slog.Debug("harmony device watcher failed to start", "error", err)
			time.Sleep(deviceWatchRetryDelay)
			continue
		}

		added := tracker.Added()
		removed := tracker.Removed()
		for added != nil || removed != nil {
			select {
			case _, ok := <-added:
				if !ok {
					added = nil
					continue
				}
				onChange()
			case _, ok := <-removed:
				if !ok {
					removed = nil
					continue
				}
				onChange()
			}
		}
		tracker.Close()
		time.Sleep(deviceWatchRetryDelay)
	}
}
