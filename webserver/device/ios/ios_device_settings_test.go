package ios

import (
	"os"
	"path/filepath"
	"runtime"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/uiautodev/uiautodev/webserver/device/internal/core"
)

func installFakeXcrunWithOutput(t *testing.T, output string) string {
	t.Helper()
	dir := t.TempDir()
	logPath := filepath.Join(dir, "xcrun.log")
	script := "#!/bin/sh\nprintf '%s\\n' \"$@\" >> " + logPath +
		"\nif [ \"$5\" = \"read\" ]; then\ncat <<'OUT'\n" + output + "\nOUT\nfi\n"
	require.NoError(t, os.WriteFile(filepath.Join(dir, "xcrun"), []byte(script), 0755))
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
	return logPath
}

func TestIOSSimulatorGetLanguageReadsFirstLanguage(t *testing.T) {
	if runtime.GOOS != "darwin" {
		t.Skip("simctl is macOS only")
	}
	logPath := installFakeXcrunWithOutput(t, "(\n    \"zh-CN\",\n    \"en-US\"\n)\n")
	d := &IOSDevice{udid: "AAAAAAAA-1111-2222-3333-444444444444", simulator: true}
	tag, err := d.GetLanguage()
	require.NoError(t, err)
	assert.Equal(t, "zh-CN", tag)
	data, err := os.ReadFile(logPath)
	require.NoError(t, err)
	assert.Contains(t, string(data), "simctl\nspawn\n"+d.udid+"\ndefaults\nread\n.GlobalPreferences\nAppleLanguages\n")
}

func installFakeXcrunLanguage(t *testing.T, languagesOut string, failLanguages bool, localeOut string) string {
	t.Helper()
	dir := t.TempDir()
	logPath := filepath.Join(dir, "xcrun.log")
	failLine := ""
	if failLanguages {
		failLine = "    exit 1\n"
	}
	script := "#!/bin/sh\nprintf '%s\\n' \"$@\" >> " + logPath +
		"\nif [ \"$5\" = \"read\" ]; then\n" +
		"  if [ \"$7\" = \"AppleLanguages\" ]; then\n    printf '%s' '" + languagesOut + "'\n" + failLine + "  fi\n" +
		"  if [ \"$7\" = \"AppleLocale\" ]; then\n    printf '%s' '" + localeOut + "'\n  fi\n" +
		"fi\n"
	require.NoError(t, os.WriteFile(filepath.Join(dir, "xcrun"), []byte(script), 0755))
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
	return logPath
}

func TestIOSSimulatorGetLanguageFallsBackToAppleLocale(t *testing.T) {
	if runtime.GOOS != "darwin" {
		t.Skip("simctl is macOS only")
	}
	logPath := installFakeXcrunLanguage(t, "", true, "zh_CN\n")
	d := &IOSDevice{udid: "AAAAAAAA-1111-2222-3333-444444444444", simulator: true}
	tag, err := d.GetLanguage()
	require.NoError(t, err)
	assert.Equal(t, "zh-CN", tag)
	data, err := os.ReadFile(logPath)
	require.NoError(t, err)
	log := string(data)
	assert.Contains(t, log, "defaults\nread\n.GlobalPreferences\nAppleLanguages\n")
	assert.Contains(t, log, "defaults\nread\n.GlobalPreferences\nAppleLocale\n")
}

func TestIOSSimulatorGetLanguageDefaultsToEnglish(t *testing.T) {
	if runtime.GOOS != "darwin" {
		t.Skip("simctl is macOS only")
	}
	installFakeXcrunLanguage(t, "(\n)\n", false, "")
	d := &IOSDevice{udid: "AAAAAAAA-1111-2222-3333-444444444444", simulator: true}
	tag, err := d.GetLanguage()
	require.NoError(t, err)
	assert.Equal(t, "en-US", tag)
}

func TestIOSGetLanguageUnsupported(t *testing.T) {
	d := &IOSDevice{udid: "00008110-000A1C2E0A88801E"}
	_, err := d.GetLanguage()
	require.ErrorIs(t, err, core.ErrSettingsUnsupported)
}

func TestIOSSimulatorSetLanguage(t *testing.T) {
	if runtime.GOOS != "darwin" {
		t.Skip("simctl is macOS only")
	}
	logPath := installFakeXcrun(t)
	d := &IOSDevice{udid: "AAAAAAAA-1111-2222-3333-444444444444", simulator: true}
	require.NoError(t, d.SetLanguage("zh-CN"))
	data, err := os.ReadFile(logPath)
	require.NoError(t, err)
	assert.Equal(t, "simctl\nspawn\n"+d.udid+"\ndefaults\nwrite\n.GlobalPreferences\nAppleLanguages\n-array\nzh-CN\n"+
		"simctl\nspawn\n"+d.udid+"\ndefaults\nwrite\n.GlobalPreferences\nAppleLocale\n-string\nzh_CN\n", string(data))
}

func TestIOSSimulatorSetCountryReadsAndWritesLocale(t *testing.T) {
	if runtime.GOOS != "darwin" {
		t.Skip("simctl is macOS only")
	}
	logPath := installFakeXcrun(t)
	d := &IOSDevice{udid: "AAAAAAAA-1111-2222-3333-444444444444", simulator: true}
	require.NoError(t, d.SetCountry("cn"))
	data, err := os.ReadFile(logPath)
	require.NoError(t, err)
	log := string(data)
	assert.Contains(t, log, "simctl\nspawn\n"+d.udid+"\ndefaults\nread\n.GlobalPreferences\nAppleLocale\n")
	assert.Contains(t, log, "simctl\nspawn\n"+d.udid+"\ndefaults\nwrite\n.GlobalPreferences\nAppleLocale\n-string\nen_CN\n")
}

func TestIOSSimulatorSetTimezone(t *testing.T) {
	if runtime.GOOS != "darwin" {
		t.Skip("simctl is macOS only")
	}
	logPath := installFakeXcrun(t)
	d := &IOSDevice{udid: "AAAAAAAA-1111-2222-3333-444444444444", simulator: true}
	require.NoError(t, d.SetTimezone("Asia/Shanghai"))
	data, err := os.ReadFile(logPath)
	require.NoError(t, err)
	assert.Equal(t, "simctl\nspawn\n"+d.udid+"\ndefaults\nwrite\n.GlobalPreferences\nAppleTimeZone\n-string\nAsia/Shanghai\n", string(data))
}

func TestIOSDeviceSettingsUnsupported(t *testing.T) {
	d := &IOSDevice{udid: "00008110-000A1C2E0A88801E"}
	require.ErrorIs(t, d.SetLanguage("zh-CN"), core.ErrSettingsUnsupported)
	require.ErrorIs(t, d.SetCountry("CN"), core.ErrSettingsUnsupported)
	require.ErrorIs(t, d.SetTimezone("Asia/Shanghai"), core.ErrSettingsUnsupported)
}

func TestIOSDeviceSettingsRejectInvalidValues(t *testing.T) {
	d := &IOSDevice{udid: "AAAAAAAA-1111-2222-3333-444444444444", simulator: true}
	assert.Error(t, d.SetLanguage("bad language"))
	assert.Error(t, d.SetCountry("CHN"))
	assert.Error(t, d.SetTimezone("../UTC"))
}

func TestSimulatorLocaleWithCountry(t *testing.T) {
	assert.Equal(t, "en_CN", simulatorLocaleWithCountry("", "CN"))
	assert.Equal(t, "zh_CN", simulatorLocaleWithCountry("zh_US", "CN"))
	assert.Equal(t, "zh_Hans_CN", simulatorLocaleWithCountry("zh_Hans_TW", "CN"))
	assert.Equal(t, "en_CN", simulatorLocaleWithCountry("", "CN"))
}
