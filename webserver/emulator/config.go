// Package emulator manages local Android virtual devices (AVDs) and iOS
// simulators: listing, creating, starting, stopping and deleting them.
package emulator

import (
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"sort"
	"strconv"
	"strings"
)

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

// exeName adds .exe on Windows.
func exeName(name string) string {
	if runtime.GOOS == "windows" {
		return name + ".exe"
	}
	return name
}

func fileExists(path string) bool {
	if path == "" {
		return false
	}
	info, err := os.Stat(path)
	return err == nil && !info.IsDir()
}

func dirExists(path string) bool {
	if path == "" {
		return false
	}
	info, err := os.Stat(path)
	return err == nil && info.IsDir()
}

func isExecutable(path string) bool {
	if !fileExists(path) {
		return false
	}
	if runtime.GOOS == "windows" {
		return true
	}
	info, err := os.Stat(path)
	if err != nil {
		return false
	}
	return info.Mode()&0111 != 0
}

// homeDir and goos are variables so tests can isolate detection.
var (
	homeDir   = os.UserHomeDir
	goos      = runtime.GOOS
	lookPath  = exec.LookPath
	getenv    = os.Getenv
	userCache = os.UserCacheDir
)

// androidSDKCandidates returns the well-known Android SDK locations in
// preference order, before the platform default.
func androidSDKCandidates() []string {
	var out []string
	for _, env := range []string{"ANDROID_HOME", "ANDROID_SDK_ROOT"} {
		if v := strings.TrimSpace(getenv(env)); v != "" {
			out = append(out, v)
		}
	}
	home, _ := homeDir()
	if home != "" {
		switch goos {
		case "darwin":
			out = append(out, filepath.Join(home, "Library", "Android", "sdk"))
		case "windows":
			if local := getenv("LOCALAPPDATA"); local != "" {
				out = append(out, filepath.Join(local, "Android", "Sdk"))
			}
			out = append(out, filepath.Join(home, "AppData", "Local", "Android", "Sdk"))
		default:
			out = append(out, filepath.Join(home, "Android", "Sdk"))
			out = append(out, filepath.Join(home, "Android", "sdk"))
		}
	}
	// Homebrew (macOS) and Linuxbrew install the command-line tools cask here.
	out = append(out,
		"/opt/homebrew/share/android-commandlinetools",
		"/usr/local/share/android-commandlinetools",
		"/home/linuxbrew/.linuxbrew/share/android-commandlinetools",
	)
	return out
}

// DetectSDK returns the first existing Android SDK directory, or the platform
// default path even when it does not exist yet so the UI can prefill it.
func DetectSDK() string {
	candidates := androidSDKCandidates()
	for _, dir := range candidates {
		if dirExists(dir) {
			return dir
		}
	}
	if len(candidates) > 0 {
		return candidates[0]
	}
	return ""
}

// avdmanagerBinaryNames lists the binary file names avdmanager uses per
// platform. Windows ships a .bat wrapper instead of an .exe.
func avdmanagerBinaryNames() []string {
	if goos == "windows" {
		return []string{"avdmanager.bat", "avdmanager.cmd", "avdmanager.exe"}
	}
	return []string{"avdmanager"}
}

// avdmanagerCandidates returns the avdmanager locations relative to sdk plus
// PATH-installed copies.
func avdmanagerCandidates(sdk string) []string {
	var out []string
	if sdk != "" {
		for _, dir := range []string{
			filepath.Join("cmdline-tools", "latest", "bin"),
			filepath.Join("cmdline-tools", "bin"),
			filepath.Join("tools", "bin"),
		} {
			for _, name := range avdmanagerBinaryNames() {
				out = append(out, filepath.Join(sdk, dir, name))
			}
		}
	}
	out = append(out,
		"/opt/homebrew/share/android-commandlinetools/cmdline-tools/latest/bin/avdmanager",
		"/usr/local/share/android-commandlinetools/cmdline-tools/latest/bin/avdmanager",
		"/home/linuxbrew/.linuxbrew/share/android-commandlinetools/cmdline-tools/latest/bin/avdmanager",
	)
	if p, err := lookPath("avdmanager"); err == nil && p != "" {
		// Prefer a real SDK path over a bare PATH hit; keep it as fallback.
		out = append(out, p)
	}
	return out
}

func detectAvdManager(sdk string) string {
	candidates := avdmanagerCandidates(sdk)
	for _, p := range candidates {
		if isExecutable(p) {
			return p
		}
	}
	if len(candidates) > 0 {
		return candidates[0]
	}
	return ""
}

func detectSimctl() string {
	if goos != "darwin" {
		return ""
	}
	for _, candidate := range []string{"/usr/bin/xcrun"} {
		if isExecutable(candidate) {
			return candidate
		}
	}
	if p, err := lookPath("xcrun"); err == nil {
		return p
	}
	return "/usr/bin/xcrun"
}

func detectEmulator(sdk string) string {
	if sdk != "" {
		candidate := filepath.Join(sdk, "emulator", exeName("emulator"))
		if isExecutable(candidate) {
			return candidate
		}
	}
	if p, err := lookPath("emulator"); err == nil && p != "" {
		return p
	}
	if sdk != "" {
		return filepath.Join(sdk, "emulator", exeName("emulator"))
	}
	return ""
}

// Detect returns the auto-detected configuration without user overrides.
func Detect() Config {
	sdk := DetectSDK()
	return Config{
		AndroidSDK:         sdk,
		AndroidEmulator:    detectEmulator(sdk),
		AndroidAvdManager:  detectAvdManager(sdk),
		AndroidSystemImage: detectDefaultSystemImage(sdk),
		IOSSimctl:          detectSimctl(),
		VPhoneCLI:          detectVPhoneCLI(),
		VPhoneLibraryRoot:  detectVPhoneLibraryRoot(),
		VPhoneLaunchpadCLI: detectVPhoneLaunchpadCLI(),
	}
}

// Resolve fills empty config fields from auto-detection and reports which
// tools are available. Explicitly configured paths are never overwritten.
func Resolve(saved Config) (Config, ToolStatus, []string) {
	detected := Detect()
	effective := saved
	if strings.TrimSpace(effective.AndroidSDK) == "" {
		effective.AndroidSDK = detected.AndroidSDK
	}
	effective.AndroidSDK = strings.TrimSpace(effective.AndroidSDK)

	sdkDetected := DetectSDK()
	if strings.TrimSpace(effective.AndroidEmulator) == "" {
		if effective.AndroidSDK != "" && effective.AndroidSDK != sdkDetected {
			effective.AndroidEmulator = detectEmulator(effective.AndroidSDK)
		} else {
			effective.AndroidEmulator = detected.AndroidEmulator
		}
	}
	if strings.TrimSpace(effective.AndroidAvdManager) == "" {
		if effective.AndroidSDK != "" && effective.AndroidSDK != sdkDetected {
			effective.AndroidAvdManager = detectAvdManager(effective.AndroidSDK)
		} else {
			effective.AndroidAvdManager = detected.AndroidAvdManager
		}
	}
	if strings.TrimSpace(effective.AndroidSystemImage) == "" {
		effective.AndroidSystemImage = detectDefaultSystemImage(effective.AndroidSDK)
	}
	if strings.TrimSpace(effective.IOSSimctl) == "" {
		effective.IOSSimctl = detected.IOSSimctl
	}
	if strings.TrimSpace(effective.VPhoneCLI) == "" {
		effective.VPhoneCLI = detected.VPhoneCLI
	}
	if strings.TrimSpace(effective.VPhoneLibraryRoot) == "" {
		effective.VPhoneLibraryRoot = detected.VPhoneLibraryRoot
	}
	if strings.TrimSpace(effective.VPhoneLaunchpadCLI) == "" {
		effective.VPhoneLaunchpadCLI = detected.VPhoneLaunchpadCLI
	}

	images := listSystemImages(effective.AndroidSDK)
	status := ToolStatus{
		AndroidSDK:         dirExists(effective.AndroidSDK),
		AndroidEmulator:    isExecutable(effective.AndroidEmulator),
		AndroidAvdManager:  isExecutable(effective.AndroidAvdManager),
		IOSSimctl:          goos == "darwin" && isExecutable(effective.IOSSimctl),
		IOSSupported:       goos == "darwin",
		VPhoneCLI:          goos == "darwin" && isExecutable(effective.VPhoneCLI),
		VPhoneLibraryRoot:  goos == "darwin" && dirExists(effective.VPhoneLibraryRoot),
		VPhoneLaunchpadCLI: goos == "darwin" && isExecutable(effective.VPhoneLaunchpadCLI),
		VPhoneSupported:    goos == "darwin",
	}
	return effective, status, images
}

// AndroidSystemImages lists installed system-image packages such as
// "system-images;android-34;google_apis;arm64-v8a".
func listSystemImages(sdk string) []string {
	if sdk == "" {
		return []string{}
	}
	root := filepath.Join(sdk, "system-images")
	apis, err := os.ReadDir(root)
	if err != nil {
		return []string{}
	}
	out := []string{}
	for _, api := range apis {
		if !api.IsDir() {
			continue
		}
		tags, err := os.ReadDir(filepath.Join(root, api.Name()))
		if err != nil {
			continue
		}
		for _, tag := range tags {
			if !tag.IsDir() {
				continue
			}
			abis, err := os.ReadDir(filepath.Join(root, api.Name(), tag.Name()))
			if err != nil {
				continue
			}
			for _, abi := range abis {
				if !abi.IsDir() {
					continue
				}
				out = append(out, "system-images;"+api.Name()+";"+tag.Name()+";"+abi.Name())
			}
		}
	}
	sortSystemImages(out)
	return out
}

func apiLevel(pkg string) int {
	parts := strings.Split(pkg, ";")
	if len(parts) < 2 {
		return 0
	}
	level := strings.TrimPrefix(parts[1], "android-")
	n, _ := strconv.Atoi(level)
	return n
}

// sortSystemImages orders packages by descending API level, then keeps a
// stable order for images of the same level (google_apis before default).
func sortSystemImages(images []string) {
	sort.SliceStable(images, func(i, j int) bool {
		li, lj := apiLevel(images[i]), apiLevel(images[j])
		if li != lj {
			return li > lj
		}
		ri, rj := strings.Contains(images[i], "google_apis"), strings.Contains(images[j], "google_apis")
		if ri != rj {
			return ri
		}
		return images[i] < images[j]
	})
}

func detectDefaultSystemImage(sdk string) string {
	images := listSystemImages(sdk)
	if len(images) == 0 {
		return ""
	}
	return images[0]
}

// ValidateName validates an Android AVD name. The rule is shared by the live
// frontend validation and the server so both agree on what is accepted.
func ValidateName(name string) error {
	return validateName(name, false)
}

// ValidateIOSName validates an iOS simulator name. simctl accepts spaces, so
// they are allowed inside the name but not at the edges.
func ValidateIOSName(name string) error {
	return validateName(name, true)
}

func validateName(name string, allowSpaces bool) error {
	name = strings.TrimSpace(name)
	if name == "" {
		return &ValidationError{Message: "name is required"}
	}
	if len(name) > 64 {
		return &ValidationError{Message: "name must be at most 64 characters"}
	}
	for i, r := range name {
		valid := (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') || r == '.' || r == '_' || r == '-'
		if allowSpaces && r == ' ' {
			valid = true
		}
		if !valid {
			return &ValidationError{Message: "name may contain only letters, numbers, '.', '_' and '-'"}
		}
		if i == 0 && (r == '.' || r == '_' || r == '-') {
			return &ValidationError{Message: "name must start with a letter or number"}
		}
	}
	return nil
}

// ValidationError marks invalid user input (HTTP 400).
type ValidationError struct{ Message string }

func (e *ValidationError) Error() string { return e.Message }

// ConflictError marks a name conflict or invalid state transition (HTTP 409).
type ConflictError struct{ Message string }

func (e *ConflictError) Error() string { return e.Message }

// NotFoundError marks a missing emulator (HTTP 404).
type NotFoundError struct{ Message string }

func (e *NotFoundError) Error() string { return e.Message }
