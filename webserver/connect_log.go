package webserver

import (
	"log/slog"

	"github.com/uiautodev/uiautodev/webserver/device"
)

type connectReleaseReason string

const (
	connectReleaseDevice       connectReleaseReason = "device_released"
	connectReleaseOwner        connectReleaseReason = "owner_released"
	connectReleaseOwnerChanged connectReleaseReason = "owner_changed"
	connectReleaseExpired      connectReleaseReason = "expired"
)

func (r connectReleaseReason) Valid() bool {
	switch r {
	case connectReleaseDevice, connectReleaseOwner, connectReleaseOwnerChanged, connectReleaseExpired:
		return true
	default:
		return false
	}
}

// releaseConnect logs the result only after attempting to close the endpoint.
// Owner-only eviction of a remote device must not close the slave's endpoint.
func releaseConnect(item *deviceCacheItem, reason connectReleaseReason) {
	remote, ok := item.device.Device.(device.RemoteDevice)
	isRemote := ok && remote.IsRemoteDevice()
	attrs := []any{"device_id", item.deviceID, "owner", item.owner, "reason", reason, "remote", isRemote}
	if isRemote && reason == connectReleaseOwner {
		slog.Info("adb connect cache evicted", attrs...)
		return
	}
	if err := item.device.ReleaseDeviceConnect(); err != nil {
		slog.Warn("adb connect release failed", append(attrs, "error", err)...)
		return
	}
	slog.Info("adb connect released", attrs...)
}
