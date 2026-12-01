package device

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestAdbArchiveName(t *testing.T) {
	names := map[string]string{
		"darwin/arm64":  "adb-darwin.zip",
		"darwin/amd64":  "adb-darwin.zip",
		"windows/amd64": "adb-windows-amd64.zip",
	}
	for platform, want := range names {
		goos, goarch, _ := strings.Cut(platform, "/")
		got, err := adbArchiveName(goos, goarch)
		require.NoError(t, err, platform)
		require.Equal(t, want, got, platform)
	}

	_, err := adbArchiveName("linux", "amd64")
	require.Error(t, err)
}
