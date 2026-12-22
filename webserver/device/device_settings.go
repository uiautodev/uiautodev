package device

import "github.com/uiautodev/uiautodev/webserver/device/internal/core"

// DeviceSettings is implemented by devices that can read or change system
// language, country and timezone.
type DeviceSettings interface {
	GetLanguage() (string, error)
	SetLanguage(language string) error
	SetCountry(country string) error
	SetTimezone(timezone string) error
}

// DeviceSettingsState is the current device settings exposed by the API.
type DeviceSettingsState struct {
	Language string `json:"language" example:"en-US"`
}

// ErrSettingsUnsupported is returned for devices that cannot change system
// language, country or timezone.
var ErrSettingsUnsupported = core.ErrSettingsUnsupported

var (
	NormalizeLanguage = core.NormalizeLanguage
	NormalizeCountry  = core.NormalizeCountry
	NormalizeTimezone = core.NormalizeTimezone
)
