package webserver

import (
	"context"
	"log/slog"

	"github.com/uiautodev/uiautodev/webserver/device"
)

// listDevicesByPlatform enumerates device IDs for the given platforms, grouped
// by platform name, without querying each device's details, so it stays fast
// even with many devices. Every requested platform is present in the result,
// with an empty slice if no devices are connected. Devices hidden by the
// server's access filter are omitted, including the ones aggregated from the
// cluster master, so MCP clients cannot discover them. Remote devices of an
// offline or disabled slave are omitted as well: they stay in the master
// snapshot for the UI, but they cannot be acquired.
func listDevicesByPlatform(ctx context.Context, types []device.DeviceType) map[string][]string {
	filter := deviceFilterFromContext(ctx)
	out := make(map[string][]string, len(types))
	for _, deviceType := range types {
		platform := deviceType.Platform()
		if _, exists := out[platform]; !exists {
			out[platform] = []string{}
		}
		manager := device.NewDeviceManager(deviceType)
		if manager == nil {
			continue
		}
		serials, err := manager.ListSerials()
		if err != nil {
			slog.Warn("listDevicesByPlatform: failed to list devices", "platform", platform, "error", err)
			continue
		}
		for _, serial := range serials {
			if id := serialID(deviceType, serial); filter.Allowed(id) {
				out[platform] = append(out[platform], id)
			}
		}
	}
	if master := getActiveClusterMaster(); master != nil {
		for _, dev := range master.RemoteDevices("") {
			if !dev.SlaveOnline || dev.Disabled {
				continue
			}
			platform := device.NormalizePlatform(dev.Platform)
			kind := dev.DeviceType
			if kind == "" {
				kind = device.DeviceKindFromProps(platform, dev.ID, dev.Props)
			}
			if remoteDeviceMatchesTypes(types, platform, kind) && filter.Allowed(dev.ID) {
				out[platform] = append(out[platform], dev.ID)
			}
		}
	}
	return out
}

// allDeviceTypes returns every supported platform type, used as the default
// when the list_devices tool is called without a platforms argument.
func allDeviceTypes() []device.DeviceType {
	return []device.DeviceType{device.Android, device.IOS, device.HarmonyOS, device.Demo, device.MyT}
}

// serialID prefixes a platform serial with its device ID prefix.
func serialID(deviceType device.DeviceType, serial string) string {
	switch deviceType {
	case device.Android:
		return "a-" + serial
	case device.IOS:
		return "i-" + serial
	case device.HarmonyOS:
		return "h-" + serial
	case device.Demo:
		return "d-" + serial
	case device.MyT:
		return "m-" + serial
	default:
		return serial
	}
}
