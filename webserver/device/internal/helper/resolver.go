package helper

import (
	"context"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"time"

	"github.com/adrg/xdg"
	"github.com/uiautodev/uiautodev/webserver/utils"
)

// helperDataHome is the base directory downloaded helpers live under. It is a
// variable so tests can point the cache at a temporary directory.
var helperDataHome = func() string { return xdg.DataHome }

// helperRetryInterval is how long a failed resolve is remembered. It keeps
// an offline daemon from paying the download timeout on every request while
// still retrying without a restart once the network is back.
const helperRetryInterval = 5 * time.Minute

// Spec describes one lazily downloaded helper.
type Spec struct {
	Name    string
	Version string
	// ArchiveName maps a platform to the zip hosted under
	// <base>/<name>/<version>/. Platforms without an archive return an error.
	ArchiveName func(goos, goarch string) (string, error)
	// SHA256 pins every hosted archive by file name. A missing entry fails
	// closed: the archive is about to be chmod 0755 and executed, so an
	// unverified download is not acceptable.
	SHA256 map[string]string
}

// Resolver memoizes the result of resolving a helper. Successful lookups are
// cached for the process lifetime; failures expire after helperRetryInterval so
// a daemon that started offline recovers by itself.
type Resolver struct {
	Spec Spec
	// now is injectable so tests can advance past helperRetryInterval.
	now func() time.Time

	mu       sync.Mutex
	path     string
	err      error
	failedAt time.Time
}

// NewResolver returns a Resolver for spec.
func NewResolver(spec Spec) *Resolver {
	return &Resolver{Spec: spec, now: time.Now}
}

// Resolve returns the path to the helper executable, downloading it when needed.
func (r *Resolver) Resolve(ctx context.Context) (string, error) {
	r.mu.Lock()
	defer r.mu.Unlock()

	if r.path != "" && utils.IsExists(r.path) {
		return r.path, nil
	}
	if r.err != nil && r.now().Sub(r.failedAt) < helperRetryInterval {
		return "", r.err
	}
	path, err := helperPath(ctx, r.Spec)
	if err != nil {
		slog.Warn("helper: resolve failed", "helper", r.Spec.Name, "error", err, "retry_in", helperRetryInterval)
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
func helperPath(ctx context.Context, spec Spec) (string, error) {
	if found := utils.FindBinary(spec.Name); filepath.IsAbs(found) && utils.IsExists(found) {
		return found, nil
	}

	dir, err := helperCacheDir(spec.Name, spec.Version)
	if err != nil {
		return "", err
	}
	exePath := filepath.Join(dir, helperExecutableName(spec.Name))
	if utils.IsExists(exePath) {
		pruneHelperVersions(spec.Name, spec.Version)
		return exePath, nil
	}
	if err := downloadHelper(ctx, spec, dir); err != nil {
		return "", err
	}
	pruneHelperVersions(spec.Name, spec.Version)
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
