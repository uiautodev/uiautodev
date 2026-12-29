package emulator

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func writeFileExecutable(t *testing.T, path string) {
	t.Helper()
	require.NoError(t, os.MkdirAll(filepath.Dir(path), 0755))
	require.NoError(t, os.WriteFile(path, []byte("#!/bin/sh\nexit 0\n"), 0755))
}

func TestResolveFillsMissingFields(t *testing.T) {
	sdk := t.TempDir()
	writeFileExecutable(t, filepath.Join(sdk, "emulator", "emulator"))
	writeFileExecutable(t, filepath.Join(sdk, "cmdline-tools", "latest", "bin", "avdmanager"))
	writeFileExecutable(t, filepath.Join(sdk, "platform-tools", "adb"))
	require.NoError(t, os.MkdirAll(filepath.Join(sdk, "system-images", "android-34", "google_apis", "arm64-v8a"), 0755))
	require.NoError(t, os.MkdirAll(filepath.Join(sdk, "system-images", "android-33", "default", "x86_64"), 0755))

	saved := Config{AndroidSDK: sdk, AndroidEmulator: "", AndroidAvdManager: ""}
	effective, status, images := Resolve(saved)
	assert.Equal(t, sdk, effective.AndroidSDK)
	assert.Equal(t, filepath.Join(sdk, "emulator", "emulator"), effective.AndroidEmulator)
	assert.Equal(t, filepath.Join(sdk, "cmdline-tools", "latest", "bin", "avdmanager"), effective.AndroidAvdManager)
	assert.Equal(t, "system-images;android-34;google_apis;arm64-v8a", effective.AndroidSystemImage)
	assert.True(t, status.AndroidSDK)
	assert.True(t, status.AndroidEmulator)
	assert.True(t, status.AndroidAvdManager)
	assert.Equal(t, []string{
		"system-images;android-34;google_apis;arm64-v8a",
		"system-images;android-33;default;x86_64",
	}, images)
}

func TestResolveKeepsConfiguredPaths(t *testing.T) {
	sdk := t.TempDir()
	emu := filepath.Join(t.TempDir(), "emulator")
	writeFileExecutable(t, emu)
	avd := filepath.Join(t.TempDir(), "avdmanager")
	writeFileExecutable(t, avd)
	effective, status, _ := Resolve(Config{
		AndroidSDK:         sdk,
		AndroidEmulator:    emu,
		AndroidAvdManager:  avd,
		AndroidSystemImage: "system-images;android-35;google_apis;arm64-v8a",
	})
	assert.Equal(t, emu, effective.AndroidEmulator)
	assert.Equal(t, avd, effective.AndroidAvdManager)
	assert.Equal(t, "system-images;android-35;google_apis;arm64-v8a", effective.AndroidSystemImage)
	assert.True(t, status.AndroidEmulator)
	assert.True(t, status.AndroidAvdManager)
	// The SDK directory exists but has no emulator binary inside; the
	// configured emulator path is what decides availability.
	assert.True(t, status.AndroidSDK)
}

func TestSortSystemImages(t *testing.T) {
	images := []string{
		"system-images;android-34;default;x86_64",
		"system-images;android-33;google_apis;arm64-v8a",
		"system-images;android-34;google_apis;arm64-v8a",
		"system-images;android-9;google_apis;x86",
	}
	sortSystemImages(images)
	assert.Equal(t, []string{
		"system-images;android-34;google_apis;arm64-v8a",
		"system-images;android-34;default;x86_64",
		"system-images;android-33;google_apis;arm64-v8a",
		"system-images;android-9;google_apis;x86",
	}, images)
}

func TestListSystemImagesEmptyTreeReturnsEmptySlice(t *testing.T) {
	sdk := t.TempDir()
	require.NoError(t, os.MkdirAll(filepath.Join(sdk, "system-images", "android-34"), 0755))
	images := listSystemImages(sdk)
	assert.NotNil(t, images)
	assert.Empty(t, images)
	data, err := json.Marshal(images)
	require.NoError(t, err)
	assert.Equal(t, "[]", string(data), "empty system images must serialise as [] not null")

	_, _, resolved := Resolve(Config{AndroidSDK: sdk})
	assert.NotNil(t, resolved)
	assert.Empty(t, resolved)
}

func TestAvdManagerWindowsBatchDetection(t *testing.T) {
	origGoos := goos
	goos = "windows"
	t.Cleanup(func() { goos = origGoos })

	sdk := t.TempDir()
	bat := filepath.Join(sdk, "cmdline-tools", "latest", "bin", "avdmanager.bat")
	writeFileExecutable(t, bat)
	assert.Equal(t, bat, detectAvdManager(sdk))

	effective, status, _ := Resolve(Config{AndroidSDK: sdk})
	assert.Equal(t, bat, effective.AndroidAvdManager)
	assert.True(t, status.AndroidAvdManager)
}

func TestValidateName(t *testing.T) {
	valid := []string{"Pixel_9", "api-34", "aBc123.x_y-z"}
	for _, name := range valid {
		assert.NoError(t, ValidateName(name), name)
	}
	invalid := []string{"", "   ", "中文", "-leading", "_under", ".dot", "with space", "slash/evil"}
	for _, name := range invalid {
		var err *ValidationError
		assert.ErrorAs(t, ValidateName(name), &err, name)
	}
	long := make([]byte, 65)
	for i := range long {
		long[i] = 'a'
	}
	var err *ValidationError
	assert.ErrorAs(t, ValidateName(string(long)), &err)

	// iOS simulator names allow inner spaces; the edges are trimmed instead.
	assert.NoError(t, ValidateIOSName("iPhone 17 Pro"))
	assert.NoError(t, ValidateIOSName("My Test 01"))
	assert.NoError(t, ValidateIOSName(" padded "))
	for _, name := range []string{"", "with/slash"} {
		assert.ErrorAs(t, ValidateIOSName(name), &err, name)
	}
}

func TestParseID(t *testing.T) {
	platform, raw, err := ParseID("a-Pixel_9_API_34")
	require.NoError(t, err)
	assert.Equal(t, PlatformAndroid, platform)
	assert.Equal(t, "Pixel_9_API_34", raw)

	platform, raw, err = ParseID("i-18D3CC49-93D4-404A-9213-2B3799F38DF0")
	require.NoError(t, err)
	assert.Equal(t, PlatformIOS, platform)
	assert.Equal(t, "18D3CC49-93D4-404A-9213-2B3799F38DF0", raw)

	var validationErr *ValidationError
	_, _, err = ParseID("x-abc")
	assert.ErrorAs(t, err, &validationErr)
	_, _, err = ParseID("a-")
	assert.ErrorAs(t, err, &validationErr)
}
