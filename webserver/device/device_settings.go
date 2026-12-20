package device

import "github.com/uiautodev/uiautodev/webserver/device/internal/core"

// DeviceSettings is implemented by devices that can change system language,
// country and timezone.
type DeviceSettings interface {
	SetLanguage(language string) error
	SetCountry(country string) error
	SetTimezone(timezone string) error
}

// ErrSettingsUnsupported is returned for devices that cannot change system
// language, country or timezone.
var ErrSettingsUnsupported = core.ErrSettingsUnsupported

var (
	NormalizeLanguage = core.NormalizeLanguage
	NormalizeCountry  = core.NormalizeCountry
	NormalizeTimezone = core.NormalizeTimezone
)
