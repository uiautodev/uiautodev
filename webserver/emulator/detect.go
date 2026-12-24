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
	vphoneCLI, vphoneRoot, vphoneLaunchpad := detectVPhonePaths()
	return Config{
		AndroidSDK:         sdk,
		AndroidEmulator:    detectEmulator(sdk),
		AndroidAvdManager:  detectAvdManager(sdk),
		AndroidSystemImage: detectDefaultSystemImage(sdk),
		IOSSimctl:          detectSimctl(),
		VPhoneCLI:          vphoneCLI,
		VPhoneLibraryRoot:  vphoneRoot,
		VPhoneLaunchpadCLI: vphoneLaunchpad,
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
