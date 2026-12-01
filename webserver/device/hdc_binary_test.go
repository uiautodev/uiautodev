package device

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestHDCArchiveName(t *testing.T) {
	names := map[string]string{
		"darwin/arm64":  "hdc-darwin-arm64.zip",
		"darwin/amd64":  "hdc-darwin-amd64.zip",
		"windows/amd64": "hdc-windows-amd64.zip",
	}
	for platform, want := range names {
		goos, goarch, _ := strings.Cut(platform, "/")
		got, err := hdcArchiveName(goos, goarch)
		require.NoError(t, err, platform)
		require.Equal(t, want, got, platform)
	}

	_, err := hdcArchiveName("linux", "amd64")
	require.Error(t, err)
}
