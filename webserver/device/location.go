package device

import "github.com/uiautodev/uiautodev/webserver/device/internal/core"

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
