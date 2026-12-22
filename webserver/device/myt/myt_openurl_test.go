package myt

import (
	"errors"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestMYTOpenURLCommand(t *testing.T) {
	assert.Equal(t,
		"am start -a android.intent.action.VIEW -d 'https://example.com/a?x=1&y=2'",
		mytOpenURLCommand("https://example.com/a?x=1&y=2"))
	assert.Equal(t,
		`am start -a android.intent.action.VIEW -d 'https://example.com/a'\''b'`,
		mytOpenURLCommand("https://example.com/a'b"))
}

func TestMYTOpenURL(t *testing.T) {
	original := runMYTOpenURL
	t.Cleanup(func() { runMYTOpenURL = original })

	var got string
	runMYTOpenURL = func(_ *MYTDevice, command string) (string, int, error) {
		got = command
		return "Starting: Intent { act=android.intent.action.VIEW }", 0, nil
	}

	device := &MYTDevice{}
	require.NoError(t, device.OpenURL("  https://example.com/a?x=1&y=2  "))
	assert.Equal(t, "am start -a android.intent.action.VIEW -d 'https://example.com/a?x=1&y=2'", got)
}

func TestMYTOpenURLAllowsErrorTextInURL(t *testing.T) {
	original := runMYTOpenURL
	t.Cleanup(func() { runMYTOpenURL = original })

	rawURL := "https://example.com/search?q=Error:foo&m=Exception%20occurred%20while%20executing"
	runMYTOpenURL = func(_ *MYTDevice, _ string) (string, int, error) {
		return "Starting: Intent { act=android.intent.action.VIEW dat=" + rawURL + " }", 0, nil
	}

	device := &MYTDevice{}
	require.NoError(t, device.OpenURL(rawURL))
}

func TestMYTOpenURLRejectsInvalidURL(t *testing.T) {
	original := runMYTOpenURL
	t.Cleanup(func() { runMYTOpenURL = original })

	called := false
	runMYTOpenURL = func(*MYTDevice, string) (string, int, error) {
		called = true
		return "", 0, nil
	}

	device := &MYTDevice{}
	for _, raw := range []string{"", "  ", "ftp://example.com", "javascript:alert(1)", "https:///no-host"} {
		require.Error(t, device.OpenURL(raw), raw)
	}
	assert.False(t, called)
}

func TestMYTOpenURLErrors(t *testing.T) {
	original := runMYTOpenURL
	t.Cleanup(func() { runMYTOpenURL = original })

	device := &MYTDevice{}

	runMYTOpenURL = func(*MYTDevice, string) (string, int, error) {
		return "", 0, errors.New("rpa disconnected")
	}
	err := device.OpenURL("https://example.com")
	require.Error(t, err)
	assert.Contains(t, err.Error(), "rpa disconnected")

	runMYTOpenURL = func(*MYTDevice, string) (string, int, error) {
		return "am: permission denied", 255, nil
	}
	err = device.OpenURL("https://example.com")
	require.Error(t, err)
	assert.Contains(t, err.Error(), "failed to open url")
	assert.Contains(t, err.Error(), "permission denied")

	runMYTOpenURL = func(*MYTDevice, string) (string, int, error) {
		return "Starting: Intent { act=android.intent.action.VIEW }\nError type 3\nError: Activity not started, unable to resolve Intent", 0, nil
	}
	err = device.OpenURL("https://example.com")
	require.Error(t, err)
	assert.Contains(t, err.Error(), "failed to open url")
	assert.Contains(t, err.Error(), "Activity not started")
}
