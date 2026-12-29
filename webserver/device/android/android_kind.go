package android

import (
	"strings"

	"github.com/uiautodev/uiautodev/webserver/device/internal/core"
)

// huaweiCloudphoneProps identify a Huawei CPH cloudphone. Writing the locale
// properties has no effect on these images, while `am update-config --locale`
// switches the language immediately.
var huaweiCloudphoneProps = []struct {
	key   string
	match func(value string) bool
}{
	{"ro.com.cph.cloud_app_engine", func(value string) bool { return value == "1" }},
	{"phone_type", func(value string) bool { return strings.EqualFold(value, "cloudphone") }},
}

// isHuaweiCloudphone reports whether device properties belong to a Huawei CPH
// cloudphone.
func isHuaweiCloudphone(props map[string]string) bool {
	for _, prop := range huaweiCloudphoneProps {
		if prop.match(strings.TrimSpace(props[prop.key])) {
			return true
		}
	}
	return false
}

// androidDeviceKind classifies a device as emulator, Huawei CPH cloudphone or
// physical. The serial alone identifies emulators; cloudphones need the
// identifying properties.
func androidDeviceKind(serial string, props map[string]string) core.DeviceKind {
	if isAndroidEmulatorSerial(serial) {
		return core.DeviceKindEmulator
	}
	if isHuaweiCloudphone(props) {
		return core.DeviceKindCloudphone
	}
	return core.DeviceKindPhysical
}

// cloudphoneProbe reads the identifying properties over the settings shell. A
// failed read is reported as an error instead of a false negative, so an
// unreachable device stays an outage rather than "not supported".
func (d *AndroidDevice) cloudphoneProbe(run settingsShellRunner) (bool, error) {
	for _, prop := range huaweiCloudphoneProps {
		out, err := run("getprop " + prop.key)
		if err != nil {
			return false, err
		}
		if prop.match(strings.TrimSpace(out)) {
			return true, nil
		}
	}
	return false, nil
}

// deviceKind reports the same classification Info() exposes as device_type,
// using targeted property reads instead of a full property dump. Emulators are
// identified by serial so they cost no extra round trip.
func (d *AndroidDevice) deviceKind(run settingsShellRunner) (core.DeviceKind, error) {
	if isAndroidEmulatorSerial(d.serial) {
		return core.DeviceKindEmulator, nil
	}
	cloudphone, err := d.cloudphoneProbe(run)
	if err != nil {
		return "", err
	}
	if cloudphone {
		return core.DeviceKindCloudphone, nil
	}
	return core.DeviceKindPhysical, nil
}

// supportsLocale reports whether the device kind has a system language
// implementation: emulators write the settings provider, Huawei CPH
// cloudphones use `am update-config`.
func supportsLocale(kind core.DeviceKind) bool {
	switch kind {
	case core.DeviceKindEmulator, core.DeviceKindCloudphone:
		return true
	default:
		return false
	}
}
