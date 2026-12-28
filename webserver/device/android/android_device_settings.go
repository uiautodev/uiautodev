package android

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/codeskyblue/go-adbkit/adb"
	"github.com/uiautodev/uiautodev/webserver/device/internal/core"
)

const androidSettingsTimeoutMs = 10000

// runAndroidSettingsShell is a seam so tests can observe commands and simulate
// failures without touching adb.
var runAndroidSettingsShell = func(d *AndroidDevice, cmd string) (string, error) {
	return runAndroidSettingsShellContext(context.Background(), d, cmd)
}

// runAndroidSettingsShellContext is the context-aware equivalent of
// runAndroidSettingsShell.
var runAndroidSettingsShellContext = func(ctx context.Context, d *AndroidDevice, cmd string) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, androidSettingsTimeoutMs*time.Millisecond)
	defer cancel()
	result, err := d.getAdbkitDevice().RunCommandV2Context(ctx, cmd)
	return androidSettingsShellResult(result, err)
}

type settingsShellRunner func(cmd string) (string, error)

func (d *AndroidDevice) settingsRunner() settingsShellRunner {
	return func(cmd string) (string, error) {
		return runAndroidSettingsShell(d, cmd)
	}
}

func (d *AndroidDevice) settingsRunnerContext(ctx context.Context) settingsShellRunner {
	return func(cmd string) (string, error) {
		return runAndroidSettingsShellContext(ctx, d, cmd)
	}
}

// androidSettingsShellResult turns a shell v2 result into stdout/error. Legacy
// shell commands do not report a remote exit status, so a rejected `settings put`
// or unknown `cmd` would otherwise look like success.
func androidSettingsShellResult(result *adb.ShellV2Result, err error) (string, error) {
	if err != nil {
		return "", err
	}
	if result == nil {
		return "", fmt.Errorf("empty shell result")
	}
	if result.ExitCode != 0 {
		message := strings.TrimSpace(string(result.Stderr))
		if message == "" {
			message = strings.TrimSpace(string(result.Stdout))
		}
		if message == "" {
			return "", fmt.Errorf("shell command exited with status %d", result.ExitCode)
		}
		return "", fmt.Errorf("shell command exited with status %d: %s", result.ExitCode, message)
	}
	return string(result.Stdout), nil
}

func androidSettingsArg(value string) string {
	return "'" + strings.ReplaceAll(value, "'", `'\''`) + "'"
}

// GetLanguage returns the emulator's current system language tag.
func (d *AndroidDevice) GetLanguage() (string, error) {
	if !isAndroidEmulatorSerial(d.serial) {
		return "", core.ErrSettingsUnsupported
	}
	tag := d.currentLocaleTag()
	if tag == "" {
		return "", fmt.Errorf("failed to read current language")
	}
	return tag, nil
}

// SetLanguage sets the system language using the device_config namespace and
// falls back to the legacy locale property on older Android versions.
func (d *AndroidDevice) SetLanguage(language string) error {
	return d.setLanguage(language, d.settingsRunner())
}

// SetLanguageContext sets the system language bounded by ctx.
func (d *AndroidDevice) SetLanguageContext(ctx context.Context, language string) error {
	return d.setLanguage(language, d.settingsRunnerContext(ctx))
}

func (d *AndroidDevice) setLanguage(language string, run settingsShellRunner) error {
	tag, err := core.NormalizeLanguage(language)
	if err != nil {
		return err
	}
	if !isAndroidEmulatorSerial(d.serial) {
		return core.ErrSettingsUnsupported
	}
	return d.applyAndroidLocaleWith(tag, run)
}

func (d *AndroidDevice) applyAndroidLocale(tag string) error {
	return d.applyAndroidLocaleWith(tag, d.settingsRunner())
}

func (d *AndroidDevice) applyAndroidLocaleWith(tag string, run settingsShellRunner) error {
	cmd := "settings put system system_locales " + androidSettingsArg(tag)
	if _, err := run(cmd); err == nil {
		return nil
	}
	_, err := run("setprop persist.sys.locale " + androidSettingsArg(tag))
	return err
}

// SetCountry updates the region part of the current system locale and the
// legacy country property.
func (d *AndroidDevice) SetCountry(country string) error {
	return d.setCountry(country, d.settingsRunner())
}

// SetCountryContext updates the system country bounded by ctx.
func (d *AndroidDevice) SetCountryContext(ctx context.Context, country string) error {
	return d.setCountry(country, d.settingsRunnerContext(ctx))
}

func (d *AndroidDevice) setCountry(country string, run settingsShellRunner) error {
	code, err := core.NormalizeCountry(country)
	if err != nil {
		return err
	}
	if !isAndroidEmulatorSerial(d.serial) {
		return core.ErrSettingsUnsupported
	}
	tag := localeWithCountry(d.currentLocaleTagWith(run), code)
	if err := d.applyAndroidLocaleWith(tag, run); err != nil {
		return err
	}
	_, _ = run("setprop persist.sys.country " + code)
	return nil
}

// SetTimezone disables automatic timezone updates and applies the new zone,
// using the alarm service first and falling back to the system property.
func (d *AndroidDevice) SetTimezone(timezone string) error {
	return d.setTimezone(timezone, d.settingsRunner())
}

// SetTimezoneContext sets the system timezone bounded by ctx.
func (d *AndroidDevice) SetTimezoneContext(ctx context.Context, timezone string) error {
	return d.setTimezone(timezone, d.settingsRunnerContext(ctx))
}

func (d *AndroidDevice) setTimezone(timezone string, run settingsShellRunner) error {
	name, err := core.NormalizeTimezone(timezone)
	if err != nil {
		return err
	}
	if !isAndroidEmulatorSerial(d.serial) {
		return core.ErrSettingsUnsupported
	}
	if _, err := run("settings put global auto_time_zone 0"); err != nil {
		return err
	}
	cmd := "cmd alarm set-timezone " + androidSettingsArg(name)
	if _, err := run(cmd); err == nil {
		return nil
	}
	_, err = run("setprop persist.sys.timezone " + androidSettingsArg(name))
	return err
}

func (d *AndroidDevice) currentLocaleTag() string {
	return d.currentLocaleTagWith(d.settingsRunner())
}

func (d *AndroidDevice) currentLocaleTagWith(run settingsShellRunner) string {
	for _, cmd := range []string{"settings get system system_locales", "getprop persist.sys.locale", "getprop ro.product.locale"} {
		if out, err := run(cmd); err == nil {
			if tag := firstLocaleTag(out); tag != "" {
				return tag
			}
		}
	}
	return ""
}

func firstLocaleTag(output string) string {
	output = strings.TrimSpace(output)
	for _, field := range strings.FieldsFunc(output, func(r rune) bool {
		return r == ',' || r == '\n' || r == '\r' || r == ' ' || r == '\t' || r == '[' || r == ']' || r == '"'
	}) {
		if field == "" || strings.EqualFold(field, "null") {
			continue
		}
		if tag, err := core.NormalizeLanguage(field); err == nil {
			return tag
		}
	}
	return ""
}

func localeWithCountry(tag, country string) string {
	tag = strings.ReplaceAll(tag, "_", "-")
	if tag == "" {
		return "en-" + country
	}
	parts := strings.Split(tag, "-")
	if len(parts) > 1 && isRegionSubtag(parts[len(parts)-1]) {
		parts[len(parts)-1] = country
		return strings.Join(parts, "-")
	}
	return tag + "-" + country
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
