package device

import (
	"archive/zip"
	"bytes"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"
)

// buildHelperZip builds an archive shaped like the ones served from
// https://dl.uiauto.dev/binaries/: the executable and its libraries at the
// archive root.
func buildHelperZip(t *testing.T, entries map[string]string) []byte {
	t.Helper()
	var buf bytes.Buffer
	w := zip.NewWriter(&buf)
	for name, content := range entries {
		f, err := w.Create(name)
		require.NoError(t, err)
		_, err = f.Write([]byte(content))
		require.NoError(t, err)
	}
	require.NoError(t, w.Close())
	return buf.Bytes()
}

func TestHelperCacheDirIncludesVersion(t *testing.T) {
	dir, err := helperCacheDir("hdc", "1.2.3")
	require.NoError(t, err)
	require.Contains(t, dir, filepath.Join("uiautodev", "hdc", "1.2.3"))
}

func TestDownloadHelper(t *testing.T) {
	exeName := helperExecutableName("hdc")
	archive := buildHelperZip(t, map[string]string{
		exeName:               "fake hdc",
		"libusb_shared.dylib": "fake libusb",
	})
	var gotPath string
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotPath = r.URL.Path
		w.Write(archive)
	}))
	defer ts.Close()

	oldBase := helperDownloadBaseURL
	helperDownloadBaseURL = ts.URL
	defer func() { helperDownloadBaseURL = oldBase }()

	dest := filepath.Join(t.TempDir(), "1.2.3")
	require.NoError(t, downloadHelper("hdc", "1.2.3", dest, func(_, _ string) (string, error) {
		return "fake.zip", nil
	}))
	require.Equal(t, "/hdc/1.2.3/fake.zip", gotPath)

	exePath := filepath.Join(dest, exeName)
	content, err := os.ReadFile(exePath)
	require.NoError(t, err)
	require.Equal(t, "fake hdc", string(content))
	info, err := os.Stat(exePath)
	require.NoError(t, err)
	if os.PathSeparator == '/' {
		require.NotZero(t, info.Mode().Perm()&0111, "helper must be executable")
	}
	require.FileExists(t, filepath.Join(dest, "libusb_shared.dylib"))
}

func TestDownloadHelperUnsupportedPlatform(t *testing.T) {
	dest := filepath.Join(t.TempDir(), "1.2.3")
	err := downloadHelper("hdc", "1.2.3", dest, func(_, _ string) (string, error) {
		return "", fmt.Errorf("no prebuilt hdc helper")
	})
	require.Error(t, err)
	require.NoDirExists(t, dest)
}

func TestDownloadHelperHTTPError(t *testing.T) {
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "not found", http.StatusNotFound)
	}))
	defer ts.Close()

	oldBase := helperDownloadBaseURL
	helperDownloadBaseURL = ts.URL
	defer func() { helperDownloadBaseURL = oldBase }()

	dest := filepath.Join(t.TempDir(), "1.2.3")
	err := downloadHelper("hdc", "1.2.3", dest, func(_, _ string) (string, error) {
		return "fake.zip", nil
	})
	require.Error(t, err)
	require.NoDirExists(t, dest)
}

func TestUnpackHelperZipExtractsHelper(t *testing.T) {
	exeName := helperExecutableName("hdc")
	data := buildHelperZip(t, map[string]string{
		exeName:               "fake hdc",
		"libusb_shared.dylib": "fake libusb",
	})
	dest := filepath.Join(t.TempDir(), "1.2.3")

	require.NoError(t, unpackHelperZip(data, dest, exeName))

	exePath := filepath.Join(dest, exeName)
	content, err := os.ReadFile(exePath)
	require.NoError(t, err)
	require.Equal(t, "fake hdc", string(content))

	info, err := os.Stat(exePath)
	require.NoError(t, err)
	if os.PathSeparator == '/' {
		require.NotZero(t, info.Mode().Perm()&0111, "helper must be executable")
	}

	lib, err := os.ReadFile(filepath.Join(dest, "libusb_shared.dylib"))
	require.NoError(t, err)
	require.Equal(t, "fake libusb", string(lib))

	// A second call must be a no-op and keep working.
	require.NoError(t, unpackHelperZip(data, dest, exeName))
	require.FileExists(t, exePath)
}

func TestUnpackHelperZipRepairsBrokenCache(t *testing.T) {
	exeName := helperExecutableName("hdc")
	data := buildHelperZip(t, map[string]string{exeName: "fake hdc"})
	dest := filepath.Join(t.TempDir(), "1.2.3")

	require.NoError(t, unpackHelperZip(data, dest, exeName))
	require.NoError(t, os.RemoveAll(filepath.Join(dest, exeName)))

	require.NoError(t, unpackHelperZip(data, dest, exeName))
	require.FileExists(t, filepath.Join(dest, exeName))
}

func TestUnpackHelperZipRequiresExecutable(t *testing.T) {
	data := buildHelperZip(t, map[string]string{"libusb_shared.dylib": "fake libusb"})
	err := unpackHelperZip(data, filepath.Join(t.TempDir(), "1.2.3"), helperExecutableName("hdc"))
	require.ErrorContains(t, err, "missing")
}

func TestUnpackHelperZipRejectsPathTraversal(t *testing.T) {
	exeName := helperExecutableName("hdc")
	data := buildHelperZip(t, map[string]string{
		exeName:        "fake hdc",
		"../../escape": "escaped",
	})
	root := t.TempDir()
	dest := filepath.Join(root, "1.2.3")

	require.NoError(t, unpackHelperZip(data, dest, exeName))

	require.NoFileExists(t, filepath.Join(filepath.Dir(root), "escape"))
	require.FileExists(t, filepath.Join(dest, "escape"))
}
