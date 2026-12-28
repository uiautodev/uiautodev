package device

import (
	"context"

	"github.com/uiautodev/uiautodev/webserver/device/internal/core"
)

type DeviceLocation = core.DeviceLocation

var (
	ErrLocationUnsupported         = core.ErrLocationUnsupported
	ErrLocationClearUnsupported    = core.ErrLocationClearUnsupported
	ErrLocationAltitudeUnsupported = core.ErrLocationAltitudeUnsupported
)

// LocationDevice is implemented by devices that can simulate a geographic
// location: Android emulators, iOS simulators, iPhones (WebDriverAgent),
// vphone machines and MYT cloud phones.
type LocationDevice interface {
	SetLocation(location DeviceLocation) error
	ClearLocation() error
}

// ContextLocationDevice is implemented by location devices that honor a caller
// context.
type ContextLocationDevice interface {
	SetLocationContext(ctx context.Context, location DeviceLocation) error
	ClearLocationContext(ctx context.Context) error
}

// SetLocationContext sets the simulated location, passing ctx to devices that
// support it.
func SetLocationContext(ctx context.Context, locator LocationDevice, location DeviceLocation) error {
	if d, ok := locator.(ContextLocationDevice); ok {
		return d.SetLocationContext(ctx, location)
	}
	if err := ctxErr(ctx); err != nil {
		return err
	}
	return locator.SetLocation(location)
}

// ClearLocationContext clears the simulated location, passing ctx to devices
// that support it.
func ClearLocationContext(ctx context.Context, locator LocationDevice) error {
	if d, ok := locator.(ContextLocationDevice); ok {
		return d.ClearLocationContext(ctx)
	}
	if err := ctxErr(ctx); err != nil {
		return err
	}
	return locator.ClearLocation()
}
