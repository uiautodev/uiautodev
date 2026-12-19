package ios

import (
	"os"
	"runtime"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/uiautodev/uiautodev/webserver/device/internal/core"
)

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
