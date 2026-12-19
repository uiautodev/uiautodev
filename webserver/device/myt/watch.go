package myt

import (
	"strings"
	"time"
)

const deviceWatchRetryDelay = 3 * time.Second

// WatchDevices watches the cached MYT inventory for cloud phone changes.
func WatchDevices(onChange func()) {
	last := ""
	for {
		mytRegistryGlobal.ensureLoaded()
		current := strings.Join(mytRegistryGlobal.listSerials(), "\n")
		if current != last {
			last = current
			onChange()
		}
		time.Sleep(deviceWatchRetryDelay)
	}
}
