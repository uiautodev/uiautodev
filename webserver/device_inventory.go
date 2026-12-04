package webserver

import (
	"fmt"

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

// deviceExists reports whether deviceID currently names a device this server
// can operate on. It is a variable so handler tests can use synthetic devices.
var deviceExists = deviceExistsInInventory

// deviceExistsInInventory resolves a local device ID against the platform's
// current serial list and a cluster-wide device ID against the master's
// snapshot. Listing errors are returned so callers can distinguish "not there"
// from "could not check".
func deviceExistsInInventory(deviceID string) (bool, error) {
	if master := getActiveClusterMaster(); master != nil {
		if _, _, ok := cluster.ParseGlobalDeviceID(deviceID); ok {
			_, found := master.Device(deviceID)
			return found, nil
		}
	}
	info, err := device.ParseDeviceID(deviceID)
	if err != nil {
		return false, nil
	}
	serials, err := listDeviceSerials(info.Type)
	if err != nil {
		return false, err
	}
	for _, serial := range serials {
		if serial == info.Serial {
			return true, nil
		}
	}
	return false, nil
}

// presenceDeviceAvailable reports whether an explicit acquisition may target
// the device. An existing session is always allowed so a heartbeat survives a
// temporary platform listing failure after the device was acquired.
func presenceDeviceAvailable(deviceID, sessionID string) (bool, error) {
	if _, ok := presenceManagerInstance.Mode(deviceID, sessionID); ok {
		return true, nil
	}
	return deviceExists(deviceID)
}
