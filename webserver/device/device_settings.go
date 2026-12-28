package device

import (
	"context"

	"github.com/uiautodev/uiautodev/webserver/device/internal/core"
)

// DeviceSettings is implemented by devices that can read or change system
// language, country and timezone.
type DeviceSettings interface {
	GetLanguage() (string, error)
	SetLanguage(language string) error
	SetCountry(country string) error
	SetTimezone(timezone string) error
}

// ContextDeviceSettings is implemented by device settings providers that honor
// a caller context.
type ContextDeviceSettings interface {
	SetLanguageContext(ctx context.Context, language string) error
	SetCountryContext(ctx context.Context, country string) error
	SetTimezoneContext(ctx context.Context, timezone string) error
}

// SetLanguageContext sets the device language, passing ctx to devices that
// support it.
func SetLanguageContext(ctx context.Context, settings DeviceSettings, language string) error {
	if s, ok := settings.(ContextDeviceSettings); ok {
		return s.SetLanguageContext(ctx, language)
	}
	if err := ctxErr(ctx); err != nil {
		return err
	}
	return settings.SetLanguage(language)
}

// SetCountryContext sets the device country, passing ctx to devices that
// support it.
func SetCountryContext(ctx context.Context, settings DeviceSettings, country string) error {
	if s, ok := settings.(ContextDeviceSettings); ok {
		return s.SetCountryContext(ctx, country)
	}
	if err := ctxErr(ctx); err != nil {
		return err
	}
	return settings.SetCountry(country)
}

// SetTimezoneContext sets the device timezone, passing ctx to devices that
// support it.
func SetTimezoneContext(ctx context.Context, settings DeviceSettings, timezone string) error {
	if s, ok := settings.(ContextDeviceSettings); ok {
		return s.SetTimezoneContext(ctx, timezone)
	}
	if err := ctxErr(ctx); err != nil {
		return err
	}
	return settings.SetTimezone(timezone)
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
