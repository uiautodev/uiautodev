package core

import (
	"errors"
	"fmt"
	"math"
)

// DeviceLocation is a geographic coordinate in degrees.
type DeviceLocation struct {
	Latitude  float64  `json:"latitude" example:"31.2304"`
	Longitude float64  `json:"longitude" example:"121.4737"`
	Altitude  *float64 `json:"altitude,omitempty" example:"10"`
}

// Validate reports whether the coordinate is finite and within the valid
// latitude/longitude ranges.
func (l DeviceLocation) Validate() error {
	if math.IsNaN(l.Latitude) || math.IsInf(l.Latitude, 0) {
		return errors.New("latitude must be a finite number")
	}
	if math.IsNaN(l.Longitude) || math.IsInf(l.Longitude, 0) {
		return errors.New("longitude must be a finite number")
	}
	if l.Latitude < -90 || l.Latitude > 90 {
		return fmt.Errorf("latitude must be between -90 and 90, got %g", l.Latitude)
	}
	if l.Longitude < -180 || l.Longitude > 180 {
		return fmt.Errorf("longitude must be between -180 and 180, got %g", l.Longitude)
	}
	if l.Altitude != nil && (math.IsNaN(*l.Altitude) || math.IsInf(*l.Altitude, 0)) {
		return errors.New("altitude must be a finite number")
	}
	return nil
}

var (
	// ErrLocationUnsupported is returned for devices without simulated
	// location support.
	ErrLocationUnsupported = errors.New("location is only supported on Android emulators, Huawei CPH cloudphones, iOS simulators, iPhones, vphone devices and MYT cloud phones")
	// ErrLocationClearUnsupported is returned when the platform can set a
	// simulated location but has no way to stop simulating it.
	ErrLocationClearUnsupported = errors.New("clearing simulated location is not supported on Android emulators, Huawei CPH cloudphones or MYT cloud phones")
	// ErrLocationAltitudeUnsupported is returned by physical iOS devices,
	// whose location simulation accepts latitude and longitude only.
	ErrLocationAltitudeUnsupported = errors.New("physical iOS location simulation supports latitude and longitude only; altitude is not supported")
)
