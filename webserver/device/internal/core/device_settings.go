package core

import (
	"errors"
	"fmt"
	"regexp"
	"strings"
)

// ErrSettingsUnsupported is returned by platforms that cannot change system
// language, country or timezone.
var ErrSettingsUnsupported = errors.New("device language, country and timezone settings are not supported on this device")

var (
	languageTagPattern  = regexp.MustCompile(`^[A-Za-z]{2,3}(?:-[A-Za-z0-9]{2,8})*$`)
	countryCodePattern  = regexp.MustCompile(`^[A-Za-z]{2}$`)
	timezoneNamePattern = regexp.MustCompile(`^[A-Za-z][A-Za-z0-9_+-]*(?:/[A-Za-z0-9_+-]+)*$`)
)

// NormalizeLanguage validates a BCP-47 language tag such as zh-CN.
func NormalizeLanguage(value string) (string, error) {
	tag := strings.ReplaceAll(strings.TrimSpace(value), "_", "-")
	if !languageTagPattern.MatchString(tag) {
		return "", fmt.Errorf("invalid language %q: expected a BCP-47 tag such as zh-CN", value)
	}
	return tag, nil
}

// NormalizeCountry validates an ISO 3166-1 alpha-2 country code such as CN.
func NormalizeCountry(value string) (string, error) {
	code := strings.TrimSpace(value)
	if !countryCodePattern.MatchString(code) {
		return "", fmt.Errorf("invalid country %q: expected an ISO 3166-1 alpha-2 code such as CN", value)
	}
	return strings.ToUpper(code), nil
}

// NormalizeTimezone validates an IANA timezone name such as Asia/Shanghai.
func NormalizeTimezone(value string) (string, error) {
	name := strings.TrimSpace(value)
	if !timezoneNamePattern.MatchString(name) {
		return "", fmt.Errorf("invalid timezone %q: expected an IANA name such as Asia/Shanghai", value)
	}
	return name, nil
}
