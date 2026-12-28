package android

import (
	"errors"
	"strings"
	"testing"

	"github.com/codeskyblue/go-adbkit/adb"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/uiautodev/uiautodev/webserver/device/internal/core"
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

func TestAndroidGetLanguageReadsCurrentLocale(t *testing.T) {
	cmds := stubAndroidSettingsShell(t, func(_ *AndroidDevice, cmd string) (string, error) {
		if strings.Contains(cmd, "get system system_locales") {
			return "en-US,zh-CN\n", nil
		}
		return "", nil
	})
	d := &AndroidDevice{serial: "emulator-5554"}
	tag, err := d.GetLanguage()
	require.NoError(t, err)
	assert.Equal(t, "en-US", tag)
	require.Len(t, *cmds, 1)
	assert.Contains(t, (*cmds)[0], "get system system_locales")
}

func TestAndroidGetLanguageFallsBackToProperty(t *testing.T) {
	cmds := stubAndroidSettingsShell(t, func(_ *AndroidDevice, cmd string) (string, error) {
		if strings.Contains(cmd, "get system system_locales") {
			return "null\n", nil
		}
		return "zh_CN\n", nil
	})
	d := &AndroidDevice{serial: "emulator-5554"}
	tag, err := d.GetLanguage()
	require.NoError(t, err)
	assert.Equal(t, "zh-CN", tag)
	require.Len(t, *cmds, 2)
	assert.Contains(t, (*cmds)[1], "getprop persist.sys.locale")
}

func TestAndroidGetLanguageUnsupportedOnRealDevice(t *testing.T) {
	cmds := stubAndroidSettingsShell(t, nil)
	d := &AndroidDevice{serial: "R58M1234567"}
	_, err := d.GetLanguage()
	require.ErrorIs(t, err, core.ErrSettingsUnsupported)
	// Only the cloudphone property probes run; nothing is changed.
	require.NotEmpty(t, *cmds)
	for _, cmd := range *cmds {
		assert.True(t, strings.HasPrefix(cmd, "getprop "), cmd)
	}
}

func TestAndroidGetLanguageOnHuaweiCloudphone(t *testing.T) {
	cmds := stubAndroidSettingsShell(t, func(_ *AndroidDevice, cmd string) (string, error) {
		switch {
		case cmd == "getprop ro.com.cph.cloud_app_engine":
			return "1\n", nil
		case strings.Contains(cmd, "get system system_locales"):
			return "zh-CN\n", nil
		}
		return "", nil
	})
	d := &AndroidDevice{serial: "hk.pongletter.com:45589"}
	tag, err := d.GetLanguage()
	require.NoError(t, err)
	assert.Equal(t, "zh-CN", tag)
	assert.Contains(t, (*cmds)[0], "getprop ro.com.cph.cloud_app_engine")
	assert.Contains(t, *cmds, "settings get system system_locales")
}

func TestAndroidGetLanguageOnCloudphoneIdentifiedByPhoneType(t *testing.T) {
	stubAndroidSettingsShell(t, func(_ *AndroidDevice, cmd string) (string, error) {
		switch {
		case cmd == "getprop ro.com.cph.cloud_app_engine":
			return "\n", nil
		case cmd == "getprop phone_type":
			return "cloudphone\n", nil
		case strings.Contains(cmd, "get system system_locales"):
			return "null\n", nil
		case strings.Contains(cmd, "getprop persist.sys.locale"):
			return "pt-BR\n", nil
		}
		return "", nil
	})
	d := &AndroidDevice{serial: "192.168.0.80:45589"}
	tag, err := d.GetLanguage()
	require.NoError(t, err)
	assert.Equal(t, "pt-BR", tag)
}

func TestAndroidSetLanguageOnHuaweiCloudphoneUsesUpdateConfig(t *testing.T) {
	cmds := stubAndroidSettingsShell(t, func(_ *AndroidDevice, cmd string) (string, error) {
		if cmd == "getprop ro.com.cph.cloud_app_engine" {
			return "1\n", nil
		}
		return "", nil
	})
	d := &AndroidDevice{serial: "hk.pongletter.com:45589"}
	require.NoError(t, d.SetLanguage("zh-CN"))
	assert.Contains(t, *cmds, "am update-config --locale 'zh-CN'")
	joined := strings.Join(*cmds, "\n")
	assert.NotContains(t, joined, "system_locales")
}

func TestAndroidSetLanguageOnCloudphoneFallsBackWhenAmCommandMissing(t *testing.T) {
	cmds := stubAndroidSettingsShell(t, func(_ *AndroidDevice, cmd string) (string, error) {
		switch {
		case cmd == "getprop ro.com.cph.cloud_app_engine":
			return "1\n", nil
		case strings.HasPrefix(cmd, "am update-config"):
			return "Error: Unknown command: update-config\n", errors.New("exit status 255")
		}
		return "", nil
	})
	d := &AndroidDevice{serial: "hk.pongletter.com:45589"}
	require.NoError(t, d.SetLanguage("zh-CN"))
	assert.Contains(t, *cmds, "settings put system system_locales 'zh-CN'")
}

func TestAndroidSetLanguageOnCloudphoneReportsAmFailure(t *testing.T) {
	cmds := stubAndroidSettingsShell(t, func(_ *AndroidDevice, cmd string) (string, error) {
		switch {
		case cmd == "getprop ro.com.cph.cloud_app_engine":
			return "1\n", nil
		case strings.HasPrefix(cmd, "am update-config"):
			return "Error: locale not allowed\n", errors.New("exit status 1")
		}
		return "", nil
	})
	d := &AndroidDevice{serial: "hk.pongletter.com:45589"}
	// Writing the locale properties has no effect on these images, so a rejected
	// locale must surface instead of being hidden by a successful settings put.
	err := d.SetLanguage("zh-CN")
	require.ErrorContains(t, err, "exit status 1")
	assert.NotContains(t, strings.Join(*cmds, "\n"), "settings put system system_locales")
}

func TestAndroidSetLanguageOnCloudphoneFallsBackOnExitStatus127(t *testing.T) {
	cmds := stubAndroidSettingsShell(t, func(_ *AndroidDevice, cmd string) (string, error) {
		switch {
		case cmd == "getprop ro.com.cph.cloud_app_engine":
			return "1\n", nil
		case strings.HasPrefix(cmd, "am update-config"):
			return androidSettingsShellResult(&adb.ShellV2Result{ExitCode: 127}, nil)
		}
		return "", nil
	})
	d := &AndroidDevice{serial: "hk.pongletter.com:45589"}
	require.NoError(t, d.SetLanguage("zh-CN"))
	assert.Contains(t, *cmds, "settings put system system_locales 'zh-CN'")
}

func TestAndroidSetLanguageOnCloudphoneDoesNotFallbackOnLocaleNotFound(t *testing.T) {
	cmds := stubAndroidSettingsShell(t, func(_ *AndroidDevice, cmd string) (string, error) {
		switch {
		case cmd == "getprop ro.com.cph.cloud_app_engine":
			return "1\n", nil
		case strings.HasPrefix(cmd, "am update-config"):
			return androidSettingsShellResult(&adb.ShellV2Result{
				Stderr:   []byte("Error: locale zh-CN not found\n"),
				ExitCode: 1,
			}, nil)
		}
		return "", nil
	})
	d := &AndroidDevice{serial: "hk.pongletter.com:45589"}
	err := d.SetLanguage("zh-CN")
	require.ErrorContains(t, err, "status 1")
	require.ErrorContains(t, err, "not found")
	assert.NotContains(t, strings.Join(*cmds, "\n"), "settings put system system_locales")
}

func TestAndroidLocaleSettingsProbeFailureIsNotUnsupported(t *testing.T) {
	stubAndroidSettingsShell(t, func(_ *AndroidDevice, cmd string) (string, error) {
		return "", errors.New("device offline")
	})
	d := &AndroidDevice{serial: "hk.pongletter.com:45589"}
	_, err := d.GetLanguage()
	require.ErrorContains(t, err, "device offline")
	require.NotErrorIs(t, err, core.ErrSettingsUnsupported)
	require.ErrorContains(t, d.SetLanguage("zh-CN"), "device offline")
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

func TestAndroidSettingsShellResultMapsExitCodeToError(t *testing.T) {
	out, err := androidSettingsShellResult(&adb.ShellV2Result{
		Stderr:   []byte("Permission denied\n"),
		ExitCode: 1,
	}, nil)
	assert.Empty(t, out)
	require.ErrorContains(t, err, "status 1")
	require.ErrorContains(t, err, "Permission denied")

	out, err = androidSettingsShellResult(&adb.ShellV2Result{
		Stdout:   []byte("cmd: not found\n"),
		ExitCode: 127,
	}, nil)
	assert.Empty(t, out)
	require.ErrorContains(t, err, "status 127")
	require.ErrorContains(t, err, "cmd: not found")

	out, err = androidSettingsShellResult(&adb.ShellV2Result{
		Stdout:   []byte("zh-CN\n"),
		ExitCode: 0,
	}, nil)
	require.NoError(t, err)
	assert.Equal(t, "zh-CN\n", out)
}

func TestAndroidSetCountryIgnoresNullLocale(t *testing.T) {
	cmds := stubAndroidSettingsShell(t, func(_ *AndroidDevice, cmd string) (string, error) {
		switch {
		case strings.Contains(cmd, "get system system_locales"):
			return "null\n", nil
		case strings.Contains(cmd, "getprop persist.sys.locale"):
			return "zh-CN\n", nil
		}
		return "", nil
	})
	d := &AndroidDevice{serial: "emulator-5554"}
	require.NoError(t, d.SetCountry("US"))
	joined := strings.Join(*cmds, "\n")
	assert.Contains(t, joined, "getprop persist.sys.locale")
	assert.Contains(t, joined, "put system system_locales 'zh-US'")
	assert.NotContains(t, joined, "null-")
}

func TestAndroidDeviceSettingsUnsupportedOnRealDevice(t *testing.T) {
	cmds := stubAndroidSettingsShell(t, nil)
	d := &AndroidDevice{serial: "R58M1234567"}
	require.ErrorIs(t, d.SetLanguage("zh-CN"), core.ErrSettingsUnsupported)
	require.ErrorIs(t, d.SetCountry("CN"), core.ErrSettingsUnsupported)
	require.ErrorIs(t, d.SetTimezone("Asia/Shanghai"), core.ErrSettingsUnsupported)
	// Country and timezone stay emulator-only; language only probes properties.
	assert.Equal(t, 2, len(*cmds))
	assert.Contains(t, (*cmds)[0], "getprop ro.com.cph.cloud_app_engine")
	assert.Contains(t, (*cmds)[1], "getprop phone_type")
}

func TestAndroidCloudphoneDoesNotSupportCountryOrTimezone(t *testing.T) {
	stubAndroidSettingsShell(t, func(_ *AndroidDevice, cmd string) (string, error) {
		if cmd == "getprop ro.com.cph.cloud_app_engine" {
			return "1\n", nil
		}
		return "", nil
	})
	d := &AndroidDevice{serial: "hk.pongletter.com:45589"}
	require.ErrorIs(t, d.SetCountry("CN"), core.ErrSettingsUnsupported)
	require.ErrorIs(t, d.SetTimezone("Asia/Shanghai"), core.ErrSettingsUnsupported)
}

func TestSupportsLocaleKinds(t *testing.T) {
	assert.True(t, supportsLocale(core.DeviceKindEmulator))
	assert.True(t, supportsLocale(core.DeviceKindCloudphone))
	for _, kind := range []core.DeviceKind{
		core.DeviceKindPhysical, core.DeviceKindSimulator, core.DeviceKindVPhone, core.DeviceKindDemo, core.DeviceKindMyT, "",
	} {
		assert.False(t, supportsLocale(kind), kind)
	}
}

func TestAndroidIsHuaweiCloudphone(t *testing.T) {
	assert.True(t, isHuaweiCloudphone(map[string]string{"ro.com.cph.cloud_app_engine": "1"}))
	assert.True(t, isHuaweiCloudphone(map[string]string{"phone_type": " cloudphone "}))
	assert.False(t, isHuaweiCloudphone(map[string]string{
		"ro.com.cph.cloud_app_engine": "0",
		"phone_type":                  "phone",
	}))
	assert.False(t, isHuaweiCloudphone(nil))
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
