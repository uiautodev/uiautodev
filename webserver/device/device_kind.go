package device

import (
	"strings"

	"github.com/uiautodev/uiautodev/webserver/device/android"
	"github.com/uiautodev/uiautodev/webserver/device/ios"
)

// NormalizePlatform maps legacy platform names to the OS platform exposed by
// the API. MYT cloud phones run Android and are reported under android.
func NormalizePlatform(platform string) string {
	if platform == MyT.String() {
		return Android.String()
	}
	return platform
}

// DeviceKindForSerial derives the concrete device kind from the backend device
// type and serial without querying the device.
func DeviceKindForSerial(deviceType DeviceType, serial string) DeviceKind {
	switch deviceType {
	case MyT:
		return DeviceKindMyT
	case Demo:
		return DeviceKindDemo
	case Android:
		if android.IsEmulatorSerial(serial) {
			return DeviceKindEmulator
		}
		return DeviceKindPhysical
	case IOS:
		if ios.IsVPhoneDevice(serial) {
			return DeviceKindVPhone
		}
		if ios.IsSimulatorUDID(serial) {
			return DeviceKindSimulator
		}
		return DeviceKindPhysical
	default:
		return ""
	}
}

// DeviceKindFromProps derives the concrete device kind from API fields for
// peers that do not report device_type yet.
func DeviceKindFromProps(platform, id string, props map[string]any) DeviceKind {
	if NormalizePlatform(platform) != platform {
		return DeviceKindMyT
	}
	switch platform {
	case "demo":
		return DeviceKindDemo
	case "ios":
		if props["vphone"] == true {
			return DeviceKindVPhone
		}
		if props["simulator"] == true {
			return DeviceKindSimulator
		}
		if _, ok := props["udid"].(string); ok {
			return DeviceKindPhysical
		}
	case "android":
		if strings.HasPrefix(id, "m-") || props["cloud_id"] != nil {
			return DeviceKindMyT
		}
		if props["emulator"] == true {
			return DeviceKindEmulator
		}
		if props["emulator"] == false {
			return DeviceKindPhysical
		}
		if serial, ok := props["serial"].(string); ok && android.IsEmulatorSerial(serial) {
			return DeviceKindEmulator
		}
		if strings.Contains(id, "emulator-") {
			return DeviceKindEmulator
		}
	}
	return ""
}
