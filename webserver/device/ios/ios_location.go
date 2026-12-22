package ios

import (
	"context"
	"strconv"

	"github.com/uiautodev/uiautodev/webserver/device/internal/core"
	"github.com/uiautodev/uiautodev/webserver/device/ios/iosnative"
)

// formatLocationPair formats a coordinate the way `simctl location set`
// expects: latitude,longitude with a dot decimal separator.
func formatLocationPair(latitude, longitude float64) string {
	return strconv.FormatFloat(latitude, 'f', -1, 64) + "," +
		strconv.FormatFloat(longitude, 'f', -1, 64)
}

// simulatorSetLocation sets the simulated location of a booted simulator.
func simulatorSetLocation(udid string, location core.DeviceLocation) error {
	ctx, cancel := context.WithTimeout(context.Background(), simulatorToolTimeout)
	defer cancel()
	_, err := runSimctl(ctx, "location", udid, "set", formatLocationPair(location.Latitude, location.Longitude))
	return err
}

// simulatorClearLocation stops any simulated location on a booted simulator.
func simulatorClearLocation(udid string) error {
	ctx, cancel := context.WithTimeout(context.Background(), simulatorToolTimeout)
	defer cancel()
	_, err := runSimctl(ctx, "location", udid, "clear")
	return err
}

// ensureIOSWDAForLocation is a seam so dispatch tests can verify which iOS
// location paths wait for vphone connectivity.
var ensureIOSWDAForLocation = func(d *IOSDevice) error { return d.EnsureWDA() }

// SetLocation simulates a location on vphone, an iOS simulator or a physical
// iPhone. Simulators use simctl, vphone uses its machine socket, and physical
// devices use go-ios (native control on iOS 27+, RSD instruments on iOS
// 17-26, lockdown simulatelocation on iOS 16 and earlier) instead of WDA.
func (d *IOSDevice) SetLocation(location core.DeviceLocation) error {
	if d.vphone {
		if err := ensureIOSWDAForLocation(d); err != nil {
			return err
		}
		return vphoneSetLocation(d.udid, location)
	}
	if d.simulator {
		return simulatorSetLocation(d.udid, location)
	}
	if location.Altitude != nil {
		return core.ErrLocationAltitudeUnsupported
	}
	switch resolvePhysicalLocationPath(d.udid, physicalIOSVersion(d.udid)) {
	case iosPhysicalLocationNative:
		ctl, err := d.requireNativeControl()
		if err != nil {
			return err
		}
		return ctl.SetLocation(iosnative.DeviceLocation{
			Latitude:  location.Latitude,
			Longitude: location.Longitude,
		})
	case iosPhysicalLocationRSD:
		return sharedRSDLocationSession(d.udid).SetLocation(location.Latitude, location.Longitude)
	default:
		return sharedSimLocationState(d.udid).SetLocation(d.udid, location.Latitude, location.Longitude)
	}
}

// ClearLocation stops simulating the location on vphone, an iOS simulator or
// a physical iPhone.
func (d *IOSDevice) ClearLocation() error {
	if d.vphone {
		if err := ensureIOSWDAForLocation(d); err != nil {
			return err
		}
		return vphoneClearLocation(d.udid)
	}
	if d.simulator {
		return simulatorClearLocation(d.udid)
	}
	switch resolvePhysicalLocationPath(d.udid, physicalIOSVersion(d.udid)) {
	case iosPhysicalLocationNative:
		ctl, err := d.requireNativeControl()
		if err != nil {
			return err
		}
		return ctl.ClearLocation()
	case iosPhysicalLocationRSD:
		return sharedRSDLocationSession(d.udid).ClearLocation()
	default:
		return sharedSimLocationState(d.udid).ClearLocation(d.udid)
	}
}
