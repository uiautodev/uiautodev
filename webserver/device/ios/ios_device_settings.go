package ios

import (
	"context"
	"strings"

	"github.com/uiautodev/uiautodev/webserver/device/internal/core"
)

func (d *IOSDevice) deviceSettingsSupported() bool {
	return d.simulator && !d.vphone
}

// GetLanguage returns the simulator's current primary system language.
func (d *IOSDevice) GetLanguage() (string, error) {
	if !d.deviceSettingsSupported() {
		return "", core.ErrSettingsUnsupported
	}
	ctx, cancel := context.WithTimeout(context.Background(), simulatorToolTimeout)
	defer cancel()
	if out, err := runSimctl(ctx, "spawn", d.udid, "defaults", "read", ".GlobalPreferences", "AppleLanguages"); err == nil {
		if tag := firstSimulatorLanguage(string(out)); tag != "" {
			return tag, nil
		}
	}
	if tag := simulatorLanguageFromLocale(d.simulatorLocale(ctx)); tag != "" {
		return tag, nil
	}
	return "en-US", nil
}

func simulatorLanguageFromLocale(locale string) string {
	locale = strings.TrimSpace(locale)
	if idx := strings.IndexByte(locale, '@'); idx >= 0 {
		locale = locale[:idx]
	}
	if tag, err := core.NormalizeLanguage(locale); err == nil {
		return tag
	}
	return firstSimulatorLanguage(locale)
}

func firstSimulatorLanguage(output string) string {
	fields := strings.FieldsFunc(output, func(r rune) bool {
		switch r {
		case '(', ')', ',', '"', ' ', '\t', '\n', '\r':
			return true
		}
		return false
	})
	for _, field := range fields {
		if field == "" {
			continue
		}
		if tag, err := core.NormalizeLanguage(field); err == nil {
			return tag
		}
	}
	return ""
}

// SetLanguage changes the system language of an iOS simulator.
func (d *IOSDevice) SetLanguage(language string) error {
	tag, err := core.NormalizeLanguage(language)
	if err != nil {
		return err
	}
	if !d.deviceSettingsSupported() {
		return core.ErrSettingsUnsupported
	}
	ctx, cancel := context.WithTimeout(context.Background(), simulatorToolTimeout)
	defer cancel()
	if _, err = runSimctl(ctx, "spawn", d.udid, "defaults", "write", ".GlobalPreferences", "AppleLanguages", "-array", tag); err != nil {
		return err
	}
	if !strings.Contains(tag, "-") {
		return nil
	}
	_, err = runSimctl(ctx, "spawn", d.udid, "defaults", "write", ".GlobalPreferences", "AppleLocale", "-string", strings.ReplaceAll(tag, "-", "_"))
	return err
}

// SetCountry changes the region part of the simulator system locale.
func (d *IOSDevice) SetCountry(country string) error {
	code, err := core.NormalizeCountry(country)
	if err != nil {
		return err
	}
	if !d.deviceSettingsSupported() {
		return core.ErrSettingsUnsupported
	}
	ctx, cancel := context.WithTimeout(context.Background(), simulatorToolTimeout)
	defer cancel()
	locale := simulatorLocaleWithCountry(d.simulatorLocale(ctx), code)
	_, err = runSimctl(ctx, "spawn", d.udid, "defaults", "write", ".GlobalPreferences", "AppleLocale", "-string", locale)
	return err
}

// SetTimezone changes the system timezone of an iOS simulator.
func (d *IOSDevice) SetTimezone(timezone string) error {
	name, err := core.NormalizeTimezone(timezone)
	if err != nil {
		return err
	}
	if !d.deviceSettingsSupported() {
		return core.ErrSettingsUnsupported
	}
	ctx, cancel := context.WithTimeout(context.Background(), simulatorToolTimeout)
	defer cancel()
	_, err = runSimctl(ctx, "spawn", d.udid, "defaults", "write", ".GlobalPreferences", "AppleTimeZone", "-string", name)
	return err
}

func (d *IOSDevice) simulatorLocale(ctx context.Context) string {
	out, err := runSimctl(ctx, "spawn", d.udid, "defaults", "read", ".GlobalPreferences", "AppleLocale")
	if err != nil {
		return ""
	}
	return strings.Trim(strings.TrimSpace(string(out)), `"'`)
}

func simulatorLocaleWithCountry(locale, country string) string {
	locale = strings.TrimSpace(locale)
	if locale == "" {
		return "en_" + country
	}
	parts := strings.FieldsFunc(locale, func(r rune) bool { return r == '_' || r == '-' })
	if len(parts) == 0 {
		return "en_" + country
	}
	if len(parts) > 1 && isRegionSubtag(parts[len(parts)-1]) {
		parts = parts[:len(parts)-1]
	}
	return strings.Join(parts, "_") + "_" + country
}

func isRegionSubtag(value string) bool {
	if len(value) == 2 {
		return true
	}
	if len(value) != 3 {
		return false
	}
	for _, r := range value {
		if r < '0' || r > '9' {
			return false
		}
	}
	return true
}
