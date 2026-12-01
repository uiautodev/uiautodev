package device

import (
	"archive/zip"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"time"

	"github.com/adrg/xdg"

	"github.com/uiautodev/uiautodev/webserver/utils"
)

// helperDownloadBaseURL is the base URL of the per-platform helper archives,
// laid out as <helper>/<version>/<archive>.
var helperDownloadBaseURL = "https://dl.uiauto.dev/binaries"

// helperDataHome is the base directory downloaded helpers live under. It is a
// variable so tests can point the cache at a temporary directory.
var helperDataHome = func() string { return xdg.DataHome }

const (
	// The archives are at most ~55 MiB. A stalled CDN must not keep the first
	// /devices request waiting for the old 10 minute timeout.
	helperDownloadTimeout = 2 * time.Minute
	maxHelperDownloadSize = 256 << 20
	// Extraction limits: helper archives only contain a single executable and
	// a few libraries, so anything larger is a corrupt or hostile zip.
	maxHelperFileSize     = 128 << 20
	maxHelperUnpackedSize = 512 << 20
	// helperRetryInterval is how long a failed resolve is remembered. It keeps
	// an offline daemon from paying the download timeout on every request while
	// still retrying without a restart once the network is back.
	helperRetryInterval = 5 * time.Minute
)

// helperSpec describes one lazily downloaded helper.
type helperSpec struct {
	name    string
	version string
	// archiveName maps a platform to the zip hosted under
	// <base>/<name>/<version>/. Platforms without an archive return an error.
	archiveName func(goos, goarch string) (string, error)
	// sha256 pins every hosted archive by file name. A missing entry fails
	// closed: the archive is about to be chmod 0755 and executed, so an
	// unverified download is not acceptable.
	sha256 map[string]string
}

// helperResolver memoizes the result of helperPath. Successful lookups are
// cached for the process lifetime; failures expire after helperRetryInterval so
// a daemon that started offline recovers by itself.
type helperResolver struct {
	spec helperSpec
	// now is injectable so tests can advance past helperRetryInterval.
	now func() time.Time

	mu       sync.Mutex
	path     string
	err      error
	failedAt time.Time
}

func newHelperResolver(spec helperSpec) *helperResolver {
	return &helperResolver{spec: spec, now: time.Now}
}

func (r *helperResolver) resolve(ctx context.Context) (string, error) {
	r.mu.Lock()
	defer r.mu.Unlock()

	if r.path != "" && utils.IsExists(r.path) {
		return r.path, nil
	}
	if r.err != nil && r.now().Sub(r.failedAt) < helperRetryInterval {
		return "", r.err
	}
	path, err := helperPath(ctx, r.spec)
	if err != nil {
		slog.Warn("helper: resolve failed", "helper", r.spec.name, "error", err, "retry_in", helperRetryInterval)
		r.err = err
		r.failedAt = r.now()
		return "", err
	}
	r.path, r.err = path, nil
	return path, nil
}

// helperPath resolves a helper executable in this order: a copy shipped next to
// the app or found on PATH, the cached download, and finally a lazy download
// from helperDownloadBaseURL. version namespaces the cache directory, so it
// must be bumped whenever the hosted archive is refreshed.
func helperPath(ctx context.Context, spec helperSpec) (string, error) {
	if found := utils.FindBinary(spec.name); filepath.IsAbs(found) && utils.IsExists(found) {
		return found, nil
	}

	dir, err := helperCacheDir(spec.name, spec.version)
	if err != nil {
		return "", err
	}
	exePath := filepath.Join(dir, helperExecutableName(spec.name))
	if utils.IsExists(exePath) {
		pruneHelperVersions(spec.name, spec.version)
		return exePath, nil
	}
	if err := downloadHelper(ctx, spec, dir); err != nil {
		return "", err
	}
	pruneHelperVersions(spec.name, spec.version)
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
	home := helperDataHome()
	if home == "" {
		return "", fmt.Errorf("data directory is not available")
	}
	return filepath.Join(home, "uiautodev", name, version), nil
}

// pruneHelperVersions removes cached copies of other versions once the current
// one is usable. ios unpacks to ~55 MiB and adb to ~18 MiB, so a long-lived
// server would otherwise keep one full copy per bumped *RemoteVersion. Failures
// only cost disk space and are ignored.
func pruneHelperVersions(name, keep string) {
	dir, err := helperCacheDir(name, keep)
	if err != nil {
		return
	}
	entries, err := os.ReadDir(filepath.Dir(dir))
	if err != nil {
		return
	}
	for _, entry := range entries {
		if !entry.IsDir() || entry.Name() == keep || strings.HasPrefix(entry.Name(), ".") {
			continue
		}
		old := filepath.Join(filepath.Dir(dir), entry.Name())
		if err := os.RemoveAll(old); err != nil {
			slog.Warn("helper: could not remove old version", "helper", name, "path", old, "error", err)
		}
	}
}

// downloadHelper fetches, verifies and unpacks the helper archive for the
// current platform. The version is part of the URL, so refreshing a helper
// means uploading a new version directory and bumping the caller's constant and
// pinned checksum together.
func downloadHelper(ctx context.Context, spec helperSpec, destDir string) error {
	file, err := spec.archiveName(runtime.GOOS, runtime.GOARCH)
	if err != nil {
		return err
	}
	wantSum, ok := spec.sha256[file]
	if !ok || strings.TrimSpace(wantSum) == "" {
		return fmt.Errorf("no pinned sha256 for %s helper archive %s", spec.name, file)
	}
	url := helperDownloadBaseURL + "/" + spec.name + "/" + spec.version + "/" + file

	slog.Info("downloading helper", "helper", spec.name, "url", url, "path", destDir)
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return fmt.Errorf("download %s helper: %w", spec.name, err)
	}
	client := &http.Client{Timeout: helperDownloadTimeout}
	resp, err := client.Do(req)
	if err != nil {
		return fmt.Errorf("download %s helper: %w", spec.name, err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("download %s helper: %s returned %s", spec.name, url, resp.Status)
	}

	data, err := io.ReadAll(io.LimitReader(resp.Body, maxHelperDownloadSize+1))
	if err != nil {
		return fmt.Errorf("read %s archive: %w", spec.name, err)
	}
	if len(data) > maxHelperDownloadSize {
		return fmt.Errorf("read %s archive: larger than %d bytes", spec.name, maxHelperDownloadSize)
	}
	sum := sha256.Sum256(data)
	if got := hex.EncodeToString(sum[:]); !strings.EqualFold(got, wantSum) {
		return fmt.Errorf("verify %s helper archive: sha256 mismatch (got %s, want %s)", spec.name, got, wantSum)
	}
	return unpackHelperZip(data, destDir, helperExecutableName(spec.name))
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

	zr, err := zip.NewReader(bytes.NewReader(data), int64(len(data)))
	if err != nil {
		return fmt.Errorf("read helper archive: %w", err)
	}
	// Validate names and declared sizes before touching the filesystem.
	type entry struct {
		file *zip.File
		rel  string
	}
	entries := make([]entry, 0, len(zr.File))
	seen := make(map[string]bool, len(zr.File))
	var total uint64
	for _, f := range zr.File {
		if f.FileInfo().IsDir() {
			continue
		}
		rel, err := archiveEntryRel(f.Name)
		if err != nil {
			return err
		}
		if seen[rel] {
			return fmt.Errorf("duplicate path %q in helper archive", f.Name)
		}
		seen[rel] = true
		if f.UncompressedSize64 > maxHelperFileSize {
			return fmt.Errorf("helper archive entry %s is larger than %d bytes", f.Name, maxHelperFileSize)
		}
		total += f.UncompressedSize64
		if total > maxHelperUnpackedSize {
			return fmt.Errorf("helper archive unpacks to more than %d bytes", maxHelperUnpackedSize)
		}
		entries = append(entries, entry{file: f, rel: rel})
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

	for _, e := range entries {
		dst := filepath.Join(tmpDir, e.rel)
		if err := os.MkdirAll(filepath.Dir(dst), 0755); err != nil {
			return fmt.Errorf("extract %s: %w", e.rel, err)
		}
		if err := extractZipEntry(e.file, dst); err != nil {
			return fmt.Errorf("extract %s: %w", e.rel, err)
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
		if !utils.IsExists(destDir) {
			return fmt.Errorf("install %s: %w", required, err)
		}
		// The directory exists but is incomplete. Move it aside instead of
		// deleting it, so a failed install (locked directory on Windows, wrong
		// permissions) can be rolled back and the old cache survives.
		backup, backupErr := os.MkdirTemp(parent, ".helper-old-")
		if backupErr != nil {
			return fmt.Errorf("install %s: %w", required, err)
		}
		if removeErr := os.Remove(backup); removeErr != nil {
			os.RemoveAll(backup)
			return fmt.Errorf("install %s: %w", required, err)
		}
		if renameErr := os.Rename(destDir, backup); renameErr != nil {
			return fmt.Errorf("install %s: %w", required, err)
		}
		if err := os.Rename(tmpDir, destDir); err != nil {
			if restoreErr := os.Rename(backup, destDir); restoreErr != nil {
				return fmt.Errorf("install %s: %w (previous cache kept at %s)", required, err, backup)
			}
			return fmt.Errorf("install %s: %w", required, err)
		}
		os.RemoveAll(backup)
	}
	return nil
}

// archiveEntryRel returns the slash-relative path an archive entry is unpacked
// to. The hosted archives are flat today, but keeping subdirectories avoids
// silently overwriting files if a helper starts shipping them.
func archiveEntryRel(name string) (string, error) {
	if name == "" {
		return "", fmt.Errorf("helper archive contains an empty path")
	}
	rel := filepath.Clean(filepath.FromSlash(name))
	if rel == "." || rel == ".." || filepath.IsAbs(rel) || filepath.VolumeName(rel) != "" ||
		strings.HasPrefix(rel, ".."+string(os.PathSeparator)) {
		return "", fmt.Errorf("unsafe path %q in helper archive", name)
	}
	return rel, nil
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
	// Trust the bytes actually written, not just the declared sizes.
	written, err := io.Copy(out, io.LimitReader(rc, maxHelperFileSize+1))
	if err != nil {
		out.Close()
		return err
	}
	if written > maxHelperFileSize {
		out.Close()
		os.Remove(dst)
		return fmt.Errorf("entry is larger than %d bytes", maxHelperFileSize)
	}
	return out.Close()
}
