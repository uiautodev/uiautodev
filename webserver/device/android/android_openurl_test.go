package android

import (
	"errors"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestAndroidOpenURLCommand(t *testing.T) {
	assert.Equal(t,
		"am start -a android.intent.action.VIEW -d https://example.com",
		androidOpenURLCommand("https://example.com"))
	assert.Equal(t,
		`am start -a android.intent.action.VIEW -d https://example.com/a\?x=1\&y=2`,
		androidOpenURLCommand("https://example.com/a?x=1&y=2"))
	assert.Equal(t,
		`am start -a android.intent.action.VIEW -d 'https://example.com/a b'\''c'`,
		androidOpenURLCommand("https://example.com/a b'c"))
}

func TestAndroidOpenURL(t *testing.T) {
	original := runOpenURLShell
	t.Cleanup(func() { runOpenURLShell = original })

	var got string
	runOpenURLShell = func(_ *AndroidDevice, command string) (string, error) {
		got = command
		return "Starting: Intent { act=android.intent.action.VIEW dat=https://example.com/... }", nil
	}

	device := &AndroidDevice{serial: "test"}
	require.NoError(t, device.OpenURL("  https://example.com/a?x=1&y=2  "))
	assert.Equal(t, `am start -a android.intent.action.VIEW -d https://example.com/a\?x=1\&y=2`, got)
}

func TestAndroidOpenURLAllowsErrorTextInURL(t *testing.T) {
	original := runOpenURLShell
	t.Cleanup(func() { runOpenURLShell = original })

	rawURL := "https://example.com/search?q=Error:foo&m=Exception%20occurred%20while%20executing"
	runOpenURLShell = func(_ *AndroidDevice, _ string) (string, error) {
		return "Starting: Intent { act=android.intent.action.VIEW dat=" + rawURL + " }", nil
	}

	device := &AndroidDevice{serial: "test"}
	require.NoError(t, device.OpenURL(rawURL))
}

func TestAndroidOpenURLRejectsInvalidURL(t *testing.T) {
	original := runOpenURLShell
	t.Cleanup(func() { runOpenURLShell = original })

	called := false
	runOpenURLShell = func(*AndroidDevice, string) (string, error) {
		called = true
		return "", nil
	}

	device := &AndroidDevice{serial: "test"}
	for _, raw := range []string{"", "  ", "ftp://example.com", "javascript:alert(1)", "https:///no-host"} {
		require.Error(t, device.OpenURL(raw), raw)
	}
	assert.False(t, called)
}

func TestAndroidOpenURLErrors(t *testing.T) {
	original := runOpenURLShell
	t.Cleanup(func() { runOpenURLShell = original })

	device := &AndroidDevice{serial: "test"}

	runOpenURLShell = func(*AndroidDevice, string) (string, error) {
		return "", errors.New("adb offline")
	}
	err := device.OpenURL("https://example.com")
	require.Error(t, err)
	assert.Contains(t, err.Error(), "adb offline")

	runOpenURLShell = func(*AndroidDevice, string) (string, error) {
		return "Starting: Intent { act=android.intent.action.VIEW }\nError type 3\nError: Activity not started, unable to resolve Intent", nil
	}
	err = device.OpenURL("https://example.com")
	require.Error(t, err)
	assert.Contains(t, err.Error(), "failed to open url")
	assert.Contains(t, err.Error(), "Activity not started")
}
