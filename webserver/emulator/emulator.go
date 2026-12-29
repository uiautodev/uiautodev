package emulator

import (
	"strings"
)

// Emulator is one managed Android virtual device or iOS simulator.
type Emulator struct {
	ID          string   `json:"id" example:"a-Pixel_7_API_34"`
	Name        string   `json:"name" example:"Pixel_7_API_34"`
	Platform    Platform `json:"platform" example:"android"`
	State       State    `json:"state" example:"stopped"`
	Running     bool     `json:"running" example:"false"`
	Device      string   `json:"device,omitempty" example:"pixel_7"`
	SystemImage string   `json:"system_image,omitempty" example:"system-images;android-34;google_apis;arm64-v8a"`
	Runtime     string   `json:"runtime,omitempty" example:"iOS 18.3"`
	// DeviceID is the device ID in the main device list once the emulator is
	// running (for example "a-emulator-5554" or "i-<UDID>"). It is empty while
	// the emulator is stopped.
	DeviceID string `json:"device_id,omitempty" example:"a-emulator-5554"`
	// SlaveID, SlaveName and Remote mark emulators aggregated from a cluster
	// slave. Remote emulator IDs use the global "r-<slave>-<id>" form.
	SlaveID   string `json:"slave_id,omitempty" example:"office-mac"`
	SlaveName string `json:"slave_name,omitempty" example:"Office Mac mini"`
	Remote    bool   `json:"remote,omitempty"`
	// VPhone VM configuration (only set for vphone machines).
	CPUCores int `json:"cpu_cores,omitempty" example:"4"`
	MemoryMB int `json:"memory_mb,omitempty" example:"6144"`
}

// Option is one selectable create option (iOS device type or runtime).
type Option struct {
	Identifier string `json:"identifier" example:"com.apple.CoreSimulator.SimDeviceType.iPhone-16"`
	Name       string `json:"name" example:"iPhone 16"`
}

// Options lists the values the create dialog can offer for each platform.
type Options struct {
	AndroidSystemImages []string `json:"android_system_images"`
	IOSDeviceTypes      []Option `json:"ios_device_types"`
	IOSRuntimes         []Option `json:"ios_runtimes"`
}

// ListResult is the response of GET /api/v1/emulators.
type ListResult struct {
	Emulators []Emulator `json:"emulators"`
	// AndroidReady reports whether the emulator binary is available to start
	// existing AVDs. AndroidCreateReady reports whether avdmanager is available
	// to create new AVDs.
	AndroidReady       bool           `json:"android_ready"`
	AndroidCreateReady bool           `json:"android_create_ready"`
	IOSReady           bool           `json:"ios_ready"`
	Options            Options        `json:"options"`
	Android            AndroidBudgets `json:"android"`
	IOS                IOSBudgets     `json:"ios"`
	AndroidError       string         `json:"android_error,omitempty"`
	IOSError           string         `json:"ios_error,omitempty"`
	VPhoneError        string         `json:"vphone_error,omitempty"`
	// Nodes lists every node whose create options are available. The local
	// node has an empty SlaveID; remote entries are added by a cluster master.
	Nodes []Node `json:"nodes"`
}

// Node describes the emulator tooling of one node for the create dialog.
type Node struct {
	SlaveID            string         `json:"slave_id,omitempty" example:"office-mac"`
	Name               string         `json:"name" example:"Office Mac mini"`
	AndroidReady       bool           `json:"android_ready"`
	AndroidCreateReady bool           `json:"android_create_ready"`
	IOSReady           bool           `json:"ios_ready"`
	Options            Options        `json:"options"`
	Android            AndroidBudgets `json:"android"`
	IOS                IOSBudgets     `json:"ios"`
}

// CreateRequest asks the server to create one emulator.
type CreateRequest struct {
	Platform    string `json:"platform" example:"android"`
	Name        string `json:"name" example:"Pixel_7_API_34"`
	Device      string `json:"device,omitempty" example:"pixel_7"`
	SystemImage string `json:"system_image,omitempty" example:"system-images;android-34;google_apis;arm64-v8a"`
	Runtime     string `json:"runtime,omitempty" example:"com.apple.CoreSimulator.SimRuntime.iOS-18-3"`
	// SlaveID creates the emulator on that cluster slave instead of locally.
	SlaveID string `json:"slave_id,omitempty" example:"office-mac"`
}

// ParseID splits an emulator ID ("a-<AVD>", "i-<UDID>" or "v-<vphone UDID>")
// into its platform and raw name/serial. The surrounding platform prefix is
// validated only; the raw part is looked up in the platform listing.
func ParseID(id string) (Platform, string, error) {
	switch {
	case strings.HasPrefix(id, "a-") && len(id) > 2:
		return PlatformAndroid, strings.TrimPrefix(id, "a-"), nil
	case strings.HasPrefix(id, "i-") && len(id) > 2:
		return PlatformIOS, strings.TrimPrefix(id, "i-"), nil
	case strings.HasPrefix(id, "v-") && len(id) > 2:
		return PlatformVPhone, strings.TrimPrefix(id, "v-"), nil
	default:
		return "", "", &ValidationError{Message: "invalid emulator id: expected a-<AVD>, i-<UDID> or v-<UDID>"}
	}
}

// AndroidID builds the API ID of an Android AVD.
func AndroidID(avd string) string { return "a-" + avd }

// IOSID builds the API ID of an iOS simulator.
func IOSID(udid string) string { return "i-" + udid }

// VPhoneID builds the API ID of a vphone machine.
func VPhoneID(udid string) string { return "v-" + udid }
