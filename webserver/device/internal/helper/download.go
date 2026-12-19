package helper

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"runtime"
	"strings"
	"time"
)

// helperDownloadBaseURL is the base URL of the per-platform helper archives,
// laid out as <helper>/<version>/<archive>.
var helperDownloadBaseURL = "https://dl.uiauto.dev/binaries"

const (
	// The archives are at most ~55 MiB. A stalled CDN must not keep the first
	// /devices request waiting for the old 10 minute timeout.
	helperDownloadTimeout = 2 * time.Minute
	maxHelperDownloadSize = 256 << 20
)

// downloadHelper fetches, verifies and unpacks the helper archive for the
// current platform. The version is part of the URL, so refreshing a helper
// means uploading a new version directory and bumping the caller's constant and
// pinned checksum together.
func downloadHelper(ctx context.Context, spec Spec, destDir string) error {
	file, err := spec.ArchiveName(runtime.GOOS, runtime.GOARCH)
	if err != nil {
		return err
	}
	wantSum, ok := spec.SHA256[file]
	if !ok || strings.TrimSpace(wantSum) == "" {
		return fmt.Errorf("no pinned sha256 for %s helper archive %s", spec.Name, file)
	}
	url := helperDownloadBaseURL + "/" + spec.Name + "/" + spec.Version + "/" + file

	slog.Info("downloading helper", "helper", spec.Name, "url", url, "path", destDir)
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return fmt.Errorf("download %s helper: %w", spec.Name, err)
	}
	client := &http.Client{Timeout: helperDownloadTimeout}
	resp, err := client.Do(req)
	if err != nil {
		return fmt.Errorf("download %s helper: %w", spec.Name, err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("download %s helper: %s returned %s", spec.Name, url, resp.Status)
	}

	data, err := io.ReadAll(io.LimitReader(resp.Body, maxHelperDownloadSize+1))
	if err != nil {
		return fmt.Errorf("read %s archive: %w", spec.Name, err)
	}
	if len(data) > maxHelperDownloadSize {
		return fmt.Errorf("read %s archive: larger than %d bytes", spec.Name, maxHelperDownloadSize)
	}
	sum := sha256.Sum256(data)
	if got := hex.EncodeToString(sum[:]); !strings.EqualFold(got, wantSum) {
		return fmt.Errorf("verify %s helper archive: sha256 mismatch (got %s, want %s)", spec.Name, got, wantSum)
	}
	return unpackHelperZip(data, destDir, helperExecutableName(spec.Name))
}
