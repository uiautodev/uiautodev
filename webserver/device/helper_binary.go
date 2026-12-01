package device

import (
	"archive/zip"
	"bytes"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"time"

	"github.com/adrg/xdg"

	"github.com/uiautodev/uiautodev/webserver/utils"
)

// helperDownloadBaseURL is the base URL of the per-platform helper archives,
// laid out as <helper>/<platform>.zip.
var helperDownloadBaseURL = "https://dl.uiauto.dev/binaries"

const (
	helperDownloadTimeout = 10 * time.Minute
	maxHelperDownloadSize = 256 << 20
)

// helperPath resolves a helper executable in this order: a copy shipped next to
// the app or found on PATH, the cached download, and finally a lazy download
// from helperDownloadBaseURL. version namespaces the cache directory, so it
// must be bumped whenever the hosted archive is refreshed.
func helperPath(name, version string, archiveName func(goos, goarch string) (string, error)) (string, error) {
	if found := utils.FindBinary(name); filepath.IsAbs(found) && utils.IsExists(found) {
		return found, nil
	}

	dir, err := helperCacheDir(name, version)
	if err != nil {
		return "", err
	}
	exePath := filepath.Join(dir, helperExecutableName(name))
	if utils.IsExists(exePath) {
		return exePath, nil
	}
	if err := downloadHelper(name, version, dir, archiveName); err != nil {
		return "", err
	}
	return exePath, nil
}

func helperExecutableName(name string) string {
	if runtime.GOOS == "windows" {
		return name + ".exe"
	}
	return name
}

// helperCacheDir returns the directory a downloaded helper is unpacked into.
func helperCacheDir(name, version string) (string, error) {
	if xdg.DataHome == "" {
		return "", fmt.Errorf("data directory is not available")
	}
	return filepath.Join(xdg.DataHome, "uiautodev", name, version), nil
}

// downloadHelper fetches and unpacks the helper archive for the current
// platform. The version is part of the URL, so refreshing a helper means
// uploading a new version directory and bumping the caller's constant.
func downloadHelper(name, version, destDir string, archiveName func(goos, goarch string) (string, error)) error {
	file, err := archiveName(runtime.GOOS, runtime.GOARCH)
	if err != nil {
		return err
	}
	url := helperDownloadBaseURL + "/" + name + "/" + version + "/" + file

	slog.Info("downloading helper", "helper", name, "url", url, "path", destDir)
	client := &http.Client{Timeout: helperDownloadTimeout}
	resp, err := client.Get(url)
	if err != nil {
		return fmt.Errorf("download %s helper: %w", name, err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("download %s helper: %s returned %s", name, url, resp.Status)
	}

	data, err := io.ReadAll(io.LimitReader(resp.Body, maxHelperDownloadSize))
	if err != nil {
		return fmt.Errorf("read %s archive: %w", name, err)
	}
	return unpackHelperZip(data, destDir, helperExecutableName(name))
}

// unpackHelperZip extracts the archive into destDir unless the required
// executable is already there. Entries are unpacked into a temporary sibling
// directory and renamed into place so a crash never leaves a partial helper
// behind.
func unpackHelperZip(data []byte, destDir, required string) error {
	requiredPath := filepath.Join(destDir, required)
	if utils.IsExists(requiredPath) {
		return nil
	}

	parent := filepath.Dir(destDir)
	if err := os.MkdirAll(parent, 0755); err != nil {
		return fmt.Errorf("create helper cache parent: %w", err)
	}
	tmpDir, err := os.MkdirTemp(parent, ".helper-")
	if err != nil {
		return fmt.Errorf("create helper temp dir: %w", err)
	}
	defer os.RemoveAll(tmpDir)

	zr, err := zip.NewReader(bytes.NewReader(data), int64(len(data)))
	if err != nil {
		return fmt.Errorf("read helper archive: %w", err)
	}
	for _, f := range zr.File {
		if f.FileInfo().IsDir() {
			continue
		}
		name := filepath.Base(f.Name)
		if name == "." || name == ".." {
			continue
		}
		if err := extractZipEntry(f, filepath.Join(tmpDir, name)); err != nil {
			return fmt.Errorf("extract %s: %w", name, err)
		}
	}

	unpackedExe := filepath.Join(tmpDir, required)
	if !utils.IsExists(unpackedExe) {
		return fmt.Errorf("helper archive is missing %s", required)
	}
	if err := os.Chmod(unpackedExe, 0755); err != nil {
		return fmt.Errorf("chmod %s: %w", required, err)
	}

	if err := os.Rename(tmpDir, destDir); err != nil {
		// Another process may have unpacked the same version first.
		if utils.IsExists(requiredPath) {
			return nil
		}
		// A leftover directory without the executable (for example after the
		// cache was partially cleaned) is replaced with the fresh copy.
		if removeErr := os.RemoveAll(destDir); removeErr != nil {
			return fmt.Errorf("clear broken helper cache: %w", removeErr)
		}
		if err := os.Rename(tmpDir, destDir); err != nil {
			return fmt.Errorf("install %s: %w", required, err)
		}
	}
	return nil
}

func extractZipEntry(f *zip.File, dst string) error {
	rc, err := f.Open()
	if err != nil {
		return err
	}
	defer rc.Close()

	out, err := os.OpenFile(dst, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, 0644)
	if err != nil {
		return err
	}
	if _, err := io.Copy(out, rc); err != nil {
		out.Close()
		return err
	}
	return out.Close()
}
