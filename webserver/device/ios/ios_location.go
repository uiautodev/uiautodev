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
// location paths wait for WebDriverAgent.
var ensureIOSWDAForLocation = func(d *IOSDevice) error { return d.EnsureWDA() }

// SetLocation simulates a location on vphone, an iOS simulator or a physical
// iPhone. iOS simulators use simctl directly so they do not need the devicekit
// runner; physical devices go through WebDriverAgent.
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
	if err := ensureIOSWDAForLocation(d); err != nil {
		return err
	}
	if d.usesIOSNativeControl() {
		ctl, err := d.requireNativeControl()
		if err != nil {
			return err
		}
		return ctl.SetLocation(iosnative.DeviceLocation{
			Latitude:  location.Latitude,
			Longitude: location.Longitude,
			Altitude:  location.Altitude,
		})
	}
	return d.wdaClient.SetLocation(location)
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
	if err := ensureIOSWDAForLocation(d); err != nil {
		return err
	}
	if d.usesIOSNativeControl() {
		ctl, err := d.requireNativeControl()
		if err != nil {
			return err
		}
		return ctl.ClearLocation()
	}
	return d.wdaClient.ClearLocation()
}
