// Package emulator manages local Android virtual devices (AVDs), iOS
// simulators and vphone machines.
package emulator

// Platform identifies the emulator platform.
type Platform string

const (
	// PlatformAndroid is an Android virtual device (AVD).
	PlatformAndroid Platform = "android"
	// PlatformIOS is an iOS simulator managed by simctl.
	PlatformIOS Platform = "ios"
	// PlatformVPhone is a virtual iPhone managed by vphone-cli / Launchpad.
	PlatformVPhone Platform = "vphone"
)

// PlatformList lists every platform supported by the emulator manager.
var PlatformList = []Platform{PlatformAndroid, PlatformIOS, PlatformVPhone}

// Valid reports whether the platform is supported.
func (p Platform) Valid() bool {
	switch p {
	case PlatformAndroid, PlatformIOS, PlatformVPhone:
		return true
	default:
		return false
	}
}

// State describes whether an emulator is running.
type State string

const (
	// StateRunning marks a booted emulator or a booted AVD.
	StateRunning State = "running"
	// StateStopped marks a shutdown emulator.
	StateStopped State = "stopped"
)

// StateList lists every emulator state.
var StateList = []State{StateRunning, StateStopped}

// Valid reports whether the state value is supported.
func (s State) Valid() bool {
	switch s {
	case StateRunning, StateStopped:
		return true
	default:
		return false
	}
}

// Config holds the tool paths used to manage emulators. Empty fields are
// filled from auto-detection when the config is read or used, so users only
// need to edit a field when the tools live in a non-standard location.
type Config struct {
	AndroidSDK         string `json:"android_sdk" example:"/Users/me/Library/Android/sdk"`
	AndroidEmulator    string `json:"android_emulator" example:"/Users/me/Library/Android/sdk/emulator/emulator"`
	AndroidAvdManager  string `json:"android_avdmanager" example:"/Users/me/Library/Android/sdk/cmdline-tools/latest/bin/avdmanager"`
	AndroidSystemImage string `json:"android_system_image" example:"system-images;android-34;google_apis;arm64-v8a"`
	IOSSimctl          string `json:"ios_simctl" example:"/usr/bin/xcrun"`
	VPhoneCLI          string `json:"vphone_cli,omitempty" example:"/Library/Application Support/vphone-launchpad/Bundles/2.19.0/VPhone.bundle/Contents/MacOS/vphone-cli"`
	VPhoneLibraryRoot  string `json:"vphone_library_root,omitempty" example:"/Users/me/.vphone/machines"`
	VPhoneLaunchpadCLI string `json:"vphone_launchpad_cli,omitempty" example:"/Applications/vphone-launchpad.app/Contents/MacOS/vphone-launchpad-cli"`
	// MaxEmulators overrides the dynamically calculated capacity per emulator
	// family. Omitted values or negative values mean automatic capacity; 0
	// disallows creating emulators of that family.
	MaxEmulators *PlatformLimits `json:"max_emulators,omitempty"`
}

// ToolStatus reports whether each configured tool path exists and is usable.
type ToolStatus struct {
	AndroidSDK         bool `json:"android_sdk"`
	AndroidEmulator    bool `json:"android_emulator"`
	AndroidAvdManager  bool `json:"android_avdmanager"`
	IOSSimctl          bool `json:"ios_simctl"`
	IOSSupported       bool `json:"ios_supported"`
	VPhoneCLI          bool `json:"vphone_cli"`
	VPhoneLibraryRoot  bool `json:"vphone_library_root"`
	VPhoneLaunchpadCLI bool `json:"vphone_launchpad_cli"`
	VPhoneSupported    bool `json:"vphone_supported"`
}

// ConfigView is the resolved emulator configuration: the configured (or
// auto-detected) paths, the raw persisted values, the raw detected defaults
// and the availability of every tool. AndroidSystemImages lists the system
// images installed in the SDK.
type ConfigView struct {
	Config
	// Saved holds the raw values persisted by the user; empty fields mean
	// auto-detection and must not be confused with the resolved paths above.
	Saved               Config     `json:"saved"`
	Detected            Config     `json:"detected"`
	Status              ToolStatus `json:"status"`
	AndroidSystemImages []string   `json:"android_system_images"`
}
