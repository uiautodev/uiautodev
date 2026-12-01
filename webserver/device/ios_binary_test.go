package device

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestIOSArchiveName(t *testing.T) {
	names := map[string]string{
		"darwin/arm64":  "ios-darwin.zip",
		"darwin/amd64":  "ios-darwin.zip",
		"windows/amd64": "ios-windows-amd64.zip",
	}
	for platform, want := range names {
		goos, goarch, _ := strings.Cut(platform, "/")
		got, err := iosArchiveName(goos, goarch)
		require.NoError(t, err, platform)
		require.Equal(t, want, got, platform)
	}

	_, err := iosArchiveName("linux", "amd64")
	require.Error(t, err)
}
