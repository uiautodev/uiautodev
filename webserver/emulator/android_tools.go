package emulator

import (
	"os"
	"path/filepath"
	"strings"

	androiddevice "github.com/uiautodev/uiautodev/webserver/device/android"
	"github.com/uiautodev/uiautodev/webserver/utils"
)

// avdHome returns the directory holding AVD definitions.
func avdHome() string {
	if v := strings.TrimSpace(getenv("ANDROID_AVD_HOME")); v != "" {
		return v
	}
	if v := strings.TrimSpace(getenv("ANDROID_USER_HOME")); v != "" {
		return filepath.Join(v, "avd")
	}
	home, _ := homeDir()
	if home == "" {
		return ""
	}
	return filepath.Join(home, ".android", "avd")
}

// toolsDirFromAvdManager resolves symlinks and returns the cmdline-tools
// directory (the parent of bin/). Homebrew installs avdmanager behind a
// symlink; the JVM tool needs its toolsdir property pointed at the real
// cmdline-tools root or it cannot find the SDK.
func toolsDirFromAvdManager(avdmanager string) string {
	if avdmanager == "" {
		return ""
	}
	resolved := avdmanager
	if real, err := filepath.EvalSymlinks(avdmanager); err == nil && real != "" {
		resolved = real
	}
	binDir := filepath.Dir(resolved)
	if filepath.Base(binDir) == "bin" {
		return filepath.Dir(binDir)
	}
	return binDir
}

// sdkRootFor infers the Android SDK root from the configured path or the
// avdmanager/cmdline-tools layout. It is used for ANDROID_HOME/ANDROID_SDK_ROOT
// so Java tools find the SDK even when Homebrew installed it outside the
// default location.
func sdkRootFor(cfg Config, toolsDir string) string {
	if sdk := strings.TrimSpace(cfg.AndroidSDK); sdk != "" {
		return sdk
	}
	if toolsDir == "" {
		return ""
	}
	parent := filepath.Dir(toolsDir)
	if filepath.Base(parent) == "cmdline-tools" {
		return filepath.Dir(parent)
	}
	if filepath.Base(toolsDir) == "cmdline-tools" {
		return parent
	}
	if filepath.Base(toolsDir) == "tools" {
		return parent
	}
	return parent
}

func setEnv(env []string, key, value string) []string {
	prefix := key + "="
	out := make([]string, 0, len(env)+1)
	for _, item := range env {
		if strings.HasPrefix(item, prefix) {
			continue
		}
		out = append(out, item)
	}
	return append(out, prefix+value)
}

func envValue(env []string, key string) string {
	prefix := key + "="
	for _, item := range env {
		if strings.HasPrefix(item, prefix) {
			return strings.TrimPrefix(item, prefix)
		}
	}
	return ""
}

// androidEnv builds the environment for Android SDK tools. It always exports
// ANDROID_HOME/ANDROID_SDK_ROOT and, when avdmanager is used, the JVM toolsdir
// property required by Homebrew-installed command-line tools.
func androidEnv(cfg Config, avdmanager string) []string {
	env := os.Environ()
	home := avdHome()
	if home != "" {
		env = setEnv(env, "ANDROID_AVD_HOME", home)
	}
	if avdmanager != "" {
		toolsDir := toolsDirFromAvdManager(avdmanager)
		if sdk := sdkRootFor(cfg, toolsDir); sdk != "" {
			env = setEnv(env, "ANDROID_HOME", sdk)
			env = setEnv(env, "ANDROID_SDK_ROOT", sdk)
		}
		if toolsDir != "" {
			opts := strings.TrimSpace(envValue(env, "AVDMANAGER_OPTS"))
			extra := "-Dcom.android.sdkmanager.toolsdir=" + toolsDir
			extra += " -Dcom.android.sdklib.toolsdir=" + toolsDir
			if opts != "" {
				extra = opts + " " + extra
			}
			env = setEnv(env, "AVDMANAGER_OPTS", extra)
		}
		return env
	}
	if sdk := strings.TrimSpace(cfg.AndroidSDK); sdk != "" {
		env = setEnv(env, "ANDROID_HOME", sdk)
		env = setEnv(env, "ANDROID_SDK_ROOT", sdk)
	}
	return env
}

// managedAdbPath resolves the hosted adb helper shared with the device layer.
// Tests replace it so adb probing never downloads helpers.
var managedAdbPath = androiddevice.AdbPath

func adbBinary(cfg Config) string {
	if sdk := strings.TrimSpace(cfg.AndroidSDK); sdk != "" {
		candidate := filepath.Join(sdk, "platform-tools", exeName("adb"))
		if isExecutable(candidate) {
			return candidate
		}
	}
	if path := managedAdbPath(); path != "" {
		return path
	}
	return utils.FindBinary("adb")
}

// parseINI parses a simple key=value Android ini file.
func parseINI(data []byte) map[string]string {
	out := map[string]string{}
	for _, raw := range strings.Split(string(data), "\n") {
		line := strings.TrimSpace(raw)
		if line == "" || strings.HasPrefix(line, "#") || strings.HasPrefix(line, ";") || strings.HasPrefix(line, "[") {
			continue
		}
		key, value, ok := strings.Cut(line, "=")
		if !ok {
			continue
		}
		out[strings.TrimSpace(key)] = strings.TrimSpace(value)
	}
	return out
}

func readINI(path string) map[string]string {
	data, err := os.ReadFile(path)
	if err != nil {
		return map[string]string{}
	}
	return parseINI(data)
}

// systemImagePackage converts an image.sysdir.1 value such as
// "system-images/android-34/google_apis/arm64-v8a/" into the package form.
func systemImagePackage(sysdir string) string {
	s := strings.Trim(strings.TrimSpace(sysdir), "/\\")
	if s == "" {
		return ""
	}
	s = strings.ReplaceAll(s, "\\", "/")
	return strings.ReplaceAll(s, "/", ";")
}
