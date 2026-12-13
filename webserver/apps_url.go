package webserver

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path"
	"strings"
	"time"

	"github.com/labstack/echo/v4"
)

// appPackageDownloadTimeout bounds one package download. Downloads of
// game-sized bundles can legitimately take a while, so it is separate from the
// device install timeout. It is a variable so tests can shorten it.
var appPackageDownloadTimeout = 30 * time.Minute

// appPackageHTTPClient downloads URL installs. It is a variable so tests can
// substitute a client bound to their test server.
var appPackageHTTPClient = &http.Client{Timeout: appPackageDownloadTimeout}

// errAppPackageDownload wraps transport, status and redirect failures so the
// HTTP layer can answer 502 instead of blaming the request.
var errAppPackageDownload = errors.New("app package download failed")

// Downloads a device package from a URL and starts installing it.
//
// Request: JSON {url: string}
// Response: 202 with APIResponse<Task>
//
// The URL must be http(s). The server streams the response into a temporary
// package carrying the device's extension (so download URLs without a file
// extension still work), under the same size limit as an upload, then queues
// the install like an uploaded package.
func appInstallURLHandler(c echo.Context) error {
	deviceID := c.Param("device_id")
	_, controller, err := appControllerLookup(deviceID)
	if err != nil {
		return writeAppError(c, err)
	}

	var req struct {
		URL string `json:"url"`
	}
	decoder := json.NewDecoder(io.LimitReader(c.Request().Body, maxAppPackageFormFieldBytes+1))
	if err := decoder.Decode(&req); err != nil {
		return writeAppError(c, errors.New(`invalid request body: expected {"url": "..."}`))
	}

	ext := controller.PackageExtension()
	source, name, err := parseAppPackageURL(strings.TrimSpace(req.URL), ext)
	if err != nil {
		return writeAppError(c, err)
	}

	// Hold a pending slot while downloading, mirroring the upload path, so a
	// burst of URL installs cannot fill the temporary disk before tasks exist.
	if !appTasks.reservePending(maxPendingTasks) {
		return writeAppError(c, errTooManyPending)
	}
	reserved := true
	defer func() {
		if reserved {
			appTasks.releasePending()
		}
	}()

	localPath, err := downloadAppPackage(c.Request().Context(), appPackageHTTPClient, source, ext)
	if err != nil {
		return writeAppError(c, err)
	}

	task, err := appTasks.enqueue(taskRequest{
		DeviceID:  deviceID,
		Type:      TaskTypeAppInstall,
		FileName:  name,
		LocalPath: localPath,
		Temporary: true,
		Reserved:  true,
	})
	if err != nil {
		os.Remove(localPath)
		return writeAppError(c, err)
	}
	reserved = false
	c.Response().Header().Set("Location", "/api/v1/tasks/"+task.ID)
	return c.JSONPretty(http.StatusAccepted, APIResponse{
		Code:    0,
		Message: "accepted",
		Data:    task,
	}, "  ")
}

// parseAppPackageURL validates a package URL and returns its display name. The
// file is always saved with the platform extension, so a download endpoint does
// not have to expose it in the path (signed and CI artifact URLs often do not).
func parseAppPackageURL(raw, ext string) (string, string, error) {
	if raw == "" {
		return "", "", errors.New("url is required")
	}
	parsed, err := url.Parse(raw)
	if err != nil {
		return "", "", fmt.Errorf("invalid url: %w", err)
	}
	switch parsed.Scheme {
	case "http", "https":
	default:
		return "", "", fmt.Errorf("unsupported url scheme %q: expected http or https", parsed.Scheme)
	}
	if parsed.Host == "" {
		return "", "", errors.New("url must include a host")
	}
	name := path.Base(parsed.Path)
	if name == "" || name == "." || name == "/" {
		name = "download" + ext
	}
	return parsed.String(), name, nil
}

// downloadAppPackage streams a package URL into a temporary file with the
// platform extension. Redirects are followed by the client, and a chunked
// response without a length is still bounded by saveAppPackage.
func downloadAppPackage(ctx context.Context, client *http.Client, rawURL, ext string) (string, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, rawURL, nil)
	if err != nil {
		return "", fmt.Errorf("%w: %v", errAppPackageDownload, err)
	}
	resp, err := client.Do(req)
	if err != nil {
		return "", fmt.Errorf("%w: %v", errAppPackageDownload, err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return "", fmt.Errorf("%w: HTTP %s", errAppPackageDownload, resp.Status)
	}
	if resp.ContentLength > maxAppPackageBytes {
		return "", errAppPackageTooLarge
	}
	localPath, err := saveAppPackage(resp.Body, ext)
	if err != nil {
		if errors.Is(err, errAppPackageTooLarge) {
			return "", err
		}
		return "", fmt.Errorf("%w: %v", errAppPackageDownload, err)
	}
	return localPath, nil
}
