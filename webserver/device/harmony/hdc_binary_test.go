package harmony

import (
	"context"
	"encoding/hex"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestHDCPathPrefersResolvedHelperOverSystemHDC(t *testing.T) {
	dir := t.TempDir()
	system := filepath.Join(dir, "hdc")
	require.NoError(t, os.WriteFile(system, []byte("#!/bin/sh\n"), 0o755))
	t.Setenv("PATH", dir)

	helperDir := t.TempDir()
	helper := filepath.Join(helperDir, "hdc")
	require.NoError(t, os.WriteFile(helper, []byte("#!/bin/sh\n"), 0o755))

	oldResolve := resolveHdcBinary
	resolveHdcBinary = func(context.Context) (string, error) { return helper, nil }
	t.Cleanup(func() { resolveHdcBinary = oldResolve })

	require.Equal(t, helper, HDCPath())
}

func TestHDCPathFallsBackToPathWhenHelperUnavailable(t *testing.T) {
	dir := t.TempDir()
	system := filepath.Join(dir, "hdc")
	require.NoError(t, os.WriteFile(system, []byte("#!/bin/sh\n"), 0o755))
	t.Setenv("PATH", dir)

	oldResolve := resolveHdcBinary
	resolveHdcBinary = func(context.Context) (string, error) { return "", errors.New("download failed") }
	t.Cleanup(func() { resolveHdcBinary = oldResolve })

	require.Equal(t, system, HDCPath())
}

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

func TestHelperArchiveIsPinned(t *testing.T) {
	platforms := []struct{ goos, goarch string }{
		{"darwin", "arm64"},
		{"darwin", "amd64"},
		{"windows", "amd64"},
	}
	spec := hdcHelper.Spec
	used := map[string]bool{}
	for _, p := range platforms {
		file, err := spec.ArchiveName(p.goos, p.goarch)
		if err != nil {
			continue
		}
		used[file] = true
		sum, ok := spec.SHA256[file]
		require.True(t, ok, "%s/%s must be pinned", spec.Name, file)
		_, err = hex.DecodeString(sum)
		require.NoError(t, err, "%s/%s must be a hex sha256", spec.Name, file)
		require.Len(t, sum, 64, "%s/%s must be a hex sha256", spec.Name, file)
	}
	require.Equal(t, len(spec.SHA256), len(used), "every pinned %s checksum must belong to a hosted archive", spec.Name)
}
