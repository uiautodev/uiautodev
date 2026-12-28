package android

import (
	"context"
	"errors"
	"fmt"
	"strconv"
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

// shellExitError records the remote exit status of a shell v2 command so
// callers can tell a missing command (127) from a rejected argument.
type shellExitError struct {
	code    int
	message string
}

func (e *shellExitError) Error() string {
	return e.message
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
			message = fmt.Sprintf("shell command exited with status %d", result.ExitCode)
		} else {
			message = fmt.Sprintf("shell command exited with status %d: %s", result.ExitCode, message)
		}
		return "", &shellExitError{code: result.ExitCode, message: message}
	}
	return string(result.Stdout), nil
}

func androidSettingsArg(value string) string {
	return "'" + strings.ReplaceAll(value, "'", `'\''`) + "'"
}

// GetLanguage returns the device's current system language tag.
func (d *AndroidDevice) GetLanguage() (string, error) {
	return d.getLanguage(d.settingsRunner())
}

func (d *AndroidDevice) getLanguage(run settingsShellRunner) (string, error) {
	kind, err := d.deviceKind(run)
	if err != nil {
		return "", err
	}
	if !supportsLocale(kind) {
		return "", core.ErrSettingsUnsupported
	}
	tag := d.currentLocaleTagWith(run)
	if tag == "" {
		return "", fmt.Errorf("failed to read current language")
	}
	return tag, nil
}

// SetLanguage switches the system language with the implementation that
// matches the device kind: emulators write the device_config namespace (falling
// back to the legacy locale property), Huawei CPH cloudphones use
// `am update-config`. Other Android kinds are unsupported.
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
	kind, err := d.deviceKind(run)
	if err != nil {
		return err
	}
	switch kind {
	case core.DeviceKindEmulator:
		return d.applyAndroidLocaleWith(tag, run)
	case core.DeviceKindCloudphone:
		return d.applyCloudphoneLocaleWith(tag, run)
	default:
		return core.ErrSettingsUnsupported
	}
}

// applyCloudphoneLocaleWith switches the language of a Huawei CPH cloudphone;
// `am update-config` also refreshes the device locale list. Writing the locale
// properties has no effect on these images, so the fallback only runs when the
// am command is missing (an image without the patch); any other failure is
// returned to the caller instead of reporting a language change that did not
// happen.
func (d *AndroidDevice) applyCloudphoneLocaleWith(tag string, run settingsShellRunner) error {
	out, err := run("am update-config --locale " + androidSettingsArg(tag))
	if err == nil {
		return nil
	}
	if !isAmUpdateConfigUnavailable(out, err) {
		return err
	}
	return d.applyAndroidLocaleWith(tag, run)
}

// isAmUpdateConfigUnavailable reports whether the failure means the image has
// no `am update-config` command, as opposed to the command rejecting the
// locale. A missing command ends with shell exit status 127 (or an explicit
// "unknown command" from `am`), while locale errors can mention "not found".
func isAmUpdateConfigUnavailable(output string, err error) bool {
	var exitErr *shellExitError
	if errors.As(err, &exitErr) && exitErr.code == 127 {
		return true
	}
	text := strings.ToLower(output)
	if err != nil {
		text += " " + strings.ToLower(err.Error())
	}
	if strings.Contains(text, "unknown command") {
		return true
	}
	marker := "status " + strconv.Itoa(127)
	for _, tail := range strings.Split(text, marker)[1:] {
		if len(tail) == 0 || tail[0] < '0' || tail[0] > '9' {
			return true
		}
	}
	return false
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
