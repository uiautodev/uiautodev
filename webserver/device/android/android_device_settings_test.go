package android

import (
	"errors"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func stubAndroidSettingsShell(t *testing.T, fn func(*AndroidDevice, string) (string, error)) *[]string {
	t.Helper()
	var cmds []string
	original := runAndroidSettingsShell
	t.Cleanup(func() { runAndroidSettingsShell = original })
	runAndroidSettingsShell = func(d *AndroidDevice, cmd string) (string, error) {
		cmds = append(cmds, cmd)
		if fn != nil {
			return fn(d, cmd)
		}
		return "", nil
	}
	return &cmds
}

func TestAndroidSetLanguageUsesSystemLocales(t *testing.T) {
	cmds := stubAndroidSettingsShell(t, nil)
	d := &AndroidDevice{serial: "emulator-5554"}
	require.NoError(t, d.SetLanguage("zh-CN"))
	require.Len(t, *cmds, 1)
	assert.Contains(t, (*cmds)[0], "put system system_locales 'zh-CN'")
}

func TestAndroidSetLanguageFallsBackToProperty(t *testing.T) {
	cmds := stubAndroidSettingsShell(t, func(_ *AndroidDevice, cmd string) (string, error) {
		if strings.Contains(cmd, "put system system_locales") {
			return "", errors.New("denied")
		}
		return "", nil
	})
	d := &AndroidDevice{serial: "emulator-5554"}
	require.NoError(t, d.SetLanguage("en-US"))
	require.Len(t, *cmds, 2)
	assert.Contains(t, (*cmds)[1], "setprop persist.sys.locale 'en-US'")
}

func TestAndroidSetLanguageRejectsInvalidTag(t *testing.T) {
	cmds := stubAndroidSettingsShell(t, nil)
	d := &AndroidDevice{serial: "emulator-5554"}
	require.Error(t, d.SetLanguage("not a locale"))
	assert.Empty(t, *cmds)
}

func TestAndroidSetCountryUpdatesLocaleAndLegacyProperty(t *testing.T) {
	cmds := stubAndroidSettingsShell(t, func(_ *AndroidDevice, cmd string) (string, error) {
		if strings.Contains(cmd, "get system system_locales") {
			return "en-US\n", nil
		}
		return "", nil
	})
	d := &AndroidDevice{serial: "emulator-5554"}
	require.NoError(t, d.SetCountry("cn"))
	joined := strings.Join(*cmds, "\n")
	assert.Contains(t, joined, "put system system_locales 'en-CN'")
	assert.Contains(t, joined, "setprop persist.sys.country CN")
}

func TestAndroidSetCountryFallsBackToEnglishLocale(t *testing.T) {
	cmds := stubAndroidSettingsShell(t, nil)
	d := &AndroidDevice{serial: "emulator-5554"}
	require.NoError(t, d.SetCountry("JP"))
	assert.Contains(t, (*cmds)[len(*cmds)-2], "put system system_locales 'en-JP'")
}

func TestAndroidLocaleWithCountry(t *testing.T) {
	assert.Equal(t, "en-CN", localeWithCountry("", "CN"))
	assert.Equal(t, "en-CN", localeWithCountry("en", "CN"))
	assert.Equal(t, "zh-CN", localeWithCountry("zh-US", "CN"))
	assert.Equal(t, "zh-Hans-CN", localeWithCountry("zh-Hans-TW", "CN"))
	assert.Equal(t, "zh-CN", localeWithCountry("zh_CN", "CN"))
}

func TestAndroidSetTimezone(t *testing.T) {
	cmds := stubAndroidSettingsShell(t, nil)
	d := &AndroidDevice{serial: "emulator-5554"}
	require.NoError(t, d.SetTimezone("Asia/Shanghai"))
	require.Len(t, *cmds, 2)
	assert.Contains(t, (*cmds)[0], "put global auto_time_zone 0")
	assert.Contains(t, (*cmds)[1], "cmd alarm set-timezone 'Asia/Shanghai'")
}

func TestAndroidSetTimezoneFallsBackToProperty(t *testing.T) {
	cmds := stubAndroidSettingsShell(t, func(_ *AndroidDevice, cmd string) (string, error) {
		if strings.Contains(cmd, "cmd alarm set-timezone") {
			return "", errors.New("unsupported")
		}
		return "", nil
	})
	d := &AndroidDevice{serial: "emulator-5554"}
	require.NoError(t, d.SetTimezone("America/New_York"))
	require.Len(t, *cmds, 3)
	assert.Contains(t, (*cmds)[2], "setprop persist.sys.timezone 'America/New_York'")
}

func TestAndroidSetTimezoneReportsAutoTimezoneError(t *testing.T) {
	cmds := stubAndroidSettingsShell(t, func(_ *AndroidDevice, cmd string) (string, error) {
		return "", errors.New("denied")
	})
	d := &AndroidDevice{serial: "emulator-5554"}
	err := d.SetTimezone("Asia/Shanghai")
	require.ErrorContains(t, err, "denied")
	require.Len(t, *cmds, 1)
}
