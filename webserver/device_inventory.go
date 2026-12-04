package webserver

import (
	"fmt"
	"net/http"

	"github.com/uiautodev/uiautodev/webserver/cluster"
	"github.com/uiautodev/uiautodev/webserver/device"
)

// listDeviceSerials is a variable so tests can inject platform inventories
// without starting adb, usbmuxd or hdc.
var listDeviceSerials = func(deviceType device.DeviceType) ([]string, error) {
	manager := device.NewDeviceManager(deviceType)
	if manager == nil {
		return nil, fmt.Errorf("unknown device type %s", deviceType)
	}
	return manager.ListSerials()
}

// deviceInventory resolves device IDs against the connected devices of one
// request. Platform listings are cached so a batch request enumerates each
// platform once instead of once per device.
type deviceInventory struct {
	serials map[device.DeviceType][]string
	errs    map[device.DeviceType]error
	loaded  map[device.DeviceType]bool
}

func newDeviceInventory() *deviceInventory {
	return &deviceInventory{
		serials: make(map[device.DeviceType][]string),
		errs:    make(map[device.DeviceType]error),
		loaded:  make(map[device.DeviceType]bool),
	}
}

// inventoryLookup is a variable so handler tests can use synthetic devices.
var inventoryLookup = lookupDeviceInInventory

func (inv *deviceInventory) exists(deviceID string) (bool, error) {
	return inventoryLookup(inv, deviceID)
}

// lookupDeviceInInventory resolves a local device ID against the platform's
// current serial list and a cluster-wide device ID against the master's
// snapshot. A remote device only counts while its slave is online and the
// device itself is usable: the snapshot keeps cached devices after a slave
// disconnects, so a bare lookup would let a stopped child node's devices be
// acquired again. Listing errors are returned so callers can distinguish "not
// there" from "could not check".
func lookupDeviceInInventory(inv *deviceInventory, deviceID string) (bool, error) {
	if master := getActiveClusterMaster(); master != nil {
		if _, _, ok := cluster.ParseGlobalDeviceID(deviceID); ok {
			dev, found := master.Device(deviceID)
			if !found || !dev.SlaveOnline || dev.Disabled {
				return false, nil
			}
			return true, nil
		}
	}
	info, err := device.ParseDeviceID(deviceID)
	if err != nil {
		return false, nil
	}
	if !inv.loaded[info.Type] {
		inv.loaded[info.Type] = true
		serials, err := listDeviceSerials(info.Type)
		if err != nil {
			inv.errs[info.Type] = err
		} else {
			inv.serials[info.Type] = serials
		}
	}
	if err := inv.errs[info.Type]; err != nil {
		return false, err
	}
	for _, serial := range inv.serials[info.Type] {
		if serial == info.Serial {
			return true, nil
		}
	}
	return false, nil
}

// clusterDeviceUnavailable reports whether deviceID is a cluster device that
// can no longer be used because its slave is offline/disabled or the device
// itself is disabled. It only reads the master's cached snapshot, so callers
// can consult it for existing sessions without turning a transient platform
// listing failure into a release.
func clusterDeviceUnavailable(deviceID string) bool {
	master := getActiveClusterMaster()
	return master != nil && master.DeviceUnavailable(deviceID)
}

// deviceExistsInInventory reports whether deviceID currently names a device
// this server can operate on. Each call starts a fresh inventory; callers that
// check several IDs should reuse a deviceInventory instead.
func deviceExistsInInventory(deviceID string) (bool, error) {
	return newDeviceInventory().exists(deviceID)
}

// checkPresenceDevice verifies one device before a new session is created.
// Missing devices are 404, while an inventory failure is 503 so it does not
// look like the device never existed.
func checkPresenceDevice(inv *deviceInventory, deviceID string) *PresenceError {
	exists, err := inv.exists(deviceID)
	if err != nil {
		return &PresenceError{
			Status:    http.StatusServiceUnavailable,
			Code:      "device_inventory_unavailable",
			Message:   "failed to verify device: " + err.Error(),
			Occupancy: freeOccupancy(deviceID),
		}
	}
	if !exists {
		return &PresenceError{
			Status:    http.StatusNotFound,
			Code:      "device_not_found",
			Message:   "device not found",
			Occupancy: freeOccupancy(deviceID),
		}
	}
	return nil
}
