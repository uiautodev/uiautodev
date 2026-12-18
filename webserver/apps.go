package webserver

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/uiautodev/uiautodev/webserver/device"

	"github.com/labstack/echo/v4"
)

// maxAppPackageBytes bounds an uploaded package. Game bundles can be several
// gigabytes, so the limit is intentionally generous.
var maxAppPackageBytes int64 = 5 << 30

// appPackageRequestSlack allows for the multipart boundaries and part headers
// on top of the package itself, so an upload right at the limit still passes
// the ContentLength pre-check. Tests may set it to zero.
var appPackageRequestSlack int64 = 1 << 20

// maxAppPackageFormFieldBytes bounds the parts of the form that are not the
// package. The API only accepts one "file" part. It is a variable so tests can
// shrink it.
var maxAppPackageFormFieldBytes int64 = 1 << 20

// maxPendingTasks bounds queued plus running tasks so a burst of uploads cannot
// fill the temporary disk. It is a variable so tests can shrink it.
var maxPendingTasks = 100

// appPackageTempDir overrides os.TempDir for uploaded packages. Tests point it
// at t.TempDir to assert that temporary files are cleaned up.
var appPackageTempDir = ""

// staleAppPackageAge is how old an upload must be before startup cleanup treats
// it as orphaned by a previous process. It is a variable so tests can shorten
// it.
var staleAppPackageAge = time.Hour

// appControllerLookup resolves the app controller for a device. It is a
// variable so tests can exercise the upload handler without a real device.
var appControllerLookup = device.GetAppController

var (
	errAppPackageTooLarge = errors.New("app package is too large")
	errTooManyPending     = errors.New("too many pending tasks; retry later")
)

// Lists installed apps on the device.
//
// Request: query `scope`: `user` (default), `system` or `all`
// Params: query scope: string enum(user,system,all) "Installed app scope (default user)."
// Response: APIResponse{data: {apps: []string = ["com.android.settings","com.android.chrome"]}}
func appsListHandler(c echo.Context) error {
	_, controller, err := device.GetAppController(c.Param("device_id"))
	if err != nil {
		return writeAppError(c, err)
	}
	scope, err := device.ParseAppScope(strings.TrimSpace(c.QueryParam("scope")))
	if err != nil {
		return writeAppError(c, err)
	}
	apps, err := controller.ListApps(scope)
	if err != nil {
		return writeAppError(c, err)
	}
	return c.JSONPretty(http.StatusOK, APIResponse{
		Code:    0,
		Message: "ok",
		Data:    map[string]any{"apps": apps},
	}, "  ")
}

// Returns the app currently in the foreground.
//
// Request: none
// Response: APIResponse{data: CurrentApp{app_id, activity}}
func appCurrentHandler(c echo.Context) error {
	_, controller, err := device.GetAppController(c.Param("device_id"))
	if err != nil {
		return writeAppError(c, err)
	}
	current, err := controller.CurrentApp()
	if err != nil {
		return writeAppError(c, err)
	}
	return c.JSONPretty(http.StatusOK, APIResponse{Code: 0, Message: "ok", Data: current}, "  ")
}

// Starts an installed app.
//
// Request: JSON {activity?: string = ".Settings"}
// Response: APIResponse{data: CurrentApp{app_id, activity}}
func appStartHandler(c echo.Context) error {
	_, controller, err := device.GetAppController(c.Param("device_id"))
	if err != nil {
		return writeAppError(c, err)
	}
	appID := strings.TrimSpace(c.Param("app_id"))
	if appID == "" {
		return writeAppError(c, errors.New("app_id is required"))
	}
	var req struct {
		Activity string `json:"activity,omitempty" example:".Settings"`
	}
	if c.Request().Body != nil {
		if err := json.NewDecoder(c.Request().Body).Decode(&req); err != nil && !errors.Is(err, io.EOF) {
			return writeAppError(c, errors.New("invalid request body"))
		}
	}
	current, err := controller.StartApp(appID, strings.TrimSpace(req.Activity))
	if err != nil {
		return writeAppError(c, err)
	}
	return c.JSONPretty(http.StatusOK, APIResponse{Code: 0, Message: "ok", Data: current}, "  ")
}

// Stops an installed app.
//
// Request: none
// Response: APIResponse{data: {app_id: string = "com.android.settings"}}
func appStopHandler(c echo.Context) error {
	_, controller, err := appControllerLookup(c.Param("device_id"))
	if err != nil {
		return writeAppError(c, err)
	}
	appID := strings.TrimSpace(c.Param("app_id"))
	if appID == "" {
		return writeAppError(c, errors.New("app_id is required"))
	}
	if err := controller.StopApp(appID); err != nil {
		return writeAppError(c, err)
	}
	return c.JSONPretty(http.StatusOK, APIResponse{
		Code:    0,
		Message: "ok",
		Data:    map[string]any{"app_id": appID},
	}, "  ")
}

// Uninstalls an installed app.
//
// Request: none
// Response: APIResponse{data: {app_id: string = "com.android.settings"}}
func appUninstallHandler(c echo.Context) error {
	_, controller, err := appControllerLookup(c.Param("device_id"))
	if err != nil {
		return writeAppError(c, err)
	}
	appID := strings.TrimSpace(c.Param("app_id"))
	if appID == "" {
		return writeAppError(c, errors.New("app_id is required"))
	}
	if err := controller.UninstallApp(appID); err != nil {
		return writeAppError(c, err)
	}
	return c.JSONPretty(http.StatusOK, APIResponse{
		Code:    0,
		Message: "ok",
		Data:    map[string]any{"app_id": appID},
	}, "  ")
}

// isJSONAppInstallRequest reports whether the body is the JSON URL install
// form instead of a multipart package upload.
func isJSONAppInstallRequest(c echo.Context) bool {
	mediaType := c.Request().Header.Get(echo.HeaderContentType)
	if i := strings.IndexByte(mediaType, ';'); i >= 0 {
		mediaType = mediaType[:i]
	}
	return strings.EqualFold(strings.TrimSpace(mediaType), echo.MIMEApplicationJSON)
}

// Uploads or downloads a device package and starts installing it.
//
// Request: multipart/form-data with the package in the `file` field (apk, hap or ipa),
// or JSON {url: string} to download and install from a URL
// Response: 202 with APIResponse<Task>
//
// A JSON body queues a server-side download from an http(s) URL instead of
// reading an upload; it returns before the download starts so clients can poll
// the task's downloading, installing and finalizing stages. Downloads are
// streamed into a temporary package carrying the device's extension (so URLs
// without a file extension still work), under the same size limit as an upload.
// Loopback, private and link-local targets (including cloud metadata addresses)
// are rejected at dial time so the endpoint cannot be used as an SSRF probe.
//
// When the master proxies this route to a slave, the returned task's
// `device_id` is rewritten to the master's global namespace
// (`r-<slave>-<local>`), matching the ID used in the request path.
func appInstallHandler(c echo.Context) error {
	deviceID := c.Param("device_id")
	_, controller, err := appControllerLookup(deviceID)
	if err != nil {
		return writeAppError(c, err)
	}
	if isJSONAppInstallRequest(c) {
		return installAppFromURL(c, deviceID, controller)
	}
	// Reject a body that cannot fit before writing anything to disk; the
	// stream limit below still catches a chunked upload without a length.
	if length := c.Request().ContentLength; length > maxAppPackageBytes+appPackageRequestSlack {
		return writeAppError(c, errAppPackageTooLarge)
	}
	// Reserve the pending slot before reading the body. Checking the count
	// before an upload and enqueueing only after it lands lets any number of
	// concurrent uploads pass the check and fill the temporary disk.
	if !appTasks.reservePending(maxPendingTasks) {
		return writeAppError(c, errTooManyPending)
	}
	reserved := true
	defer func() {
		if reserved {
			appTasks.releasePending()
		}
	}()

	ext := controller.PackageExtension()
	localPath, name, err := receiveAppPackage(c, ext)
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

// MatchAppPackage returns the first dropped local package that matches the
// device's package extension, validating that it is a non-empty regular file.
// The desktop app calls it before reporting install progress, so dropping a
// non-package never flashes "installing". It shares the upload handler's
// extension and file checks.
func MatchAppPackage(deviceID string, localPaths []string) (localPath, name string, err error) {
	_, controller, err := appControllerLookup(deviceID)
	if err != nil {
		return "", "", err
	}
	ext := controller.PackageExtension()
	for _, path := range localPaths {
		if strings.EqualFold(filepath.Ext(path), ext) {
			localPath = path
			break
		}
	}
	if localPath == "" {
		return "", "", fmt.Errorf("drop a %s package", ext)
	}
	info, err := os.Stat(localPath)
	if err != nil {
		return "", "", fmt.Errorf("read dropped package: %w", err)
	}
	if !info.Mode().IsRegular() {
		return "", "", errors.New("dropped package is not a regular file")
	}
	if info.Size() == 0 {
		return "", "", errors.New("dropped package is empty")
	}
	return localPath, filepath.Base(localPath), nil
}

// InstallAppPath installs a package that MatchAppPackage already validated,
// waiting for the queued task to finish. onStart, if set, runs when the device
// starts the install, so callers only report progress once it runs.
func InstallAppPath(deviceID, localPath string, onStart func()) error {
	return InstallAppPathWithProgress(deviceID, localPath, onStart, nil)
}

// InstallAppPathWithProgress is InstallAppPath plus byte progress for callers
// that install a local path directly, such as the desktop file drop.
func InstallAppPathWithProgress(deviceID, localPath string, onStart func(), onProgress func(sent, total int64)) error {
	task, err := appTasks.enqueue(taskRequest{
		DeviceID:   deviceID,
		Type:       TaskTypeAppInstall,
		FileName:   filepath.Base(localPath),
		LocalPath:  localPath,
		Temporary:  false,
		OnStart:    onStart,
		OnProgress: onProgress,
	})
	if err != nil {
		return err
	}
	final, ok := appTasks.wait(task.ID)
	if !ok {
		return errors.New("install task disappeared")
	}
	if final.Status == TaskStatusFailed {
		return errors.New(final.Error)
	}
	return nil
}

// receiveAppPackage streams the "file" part of a multipart upload into a
// temporary file and returns its path and the client filename.
func receiveAppPackage(c echo.Context, ext string) (string, string, error) {
	reader, err := c.Request().MultipartReader()
	if err != nil {
		return "", "", errors.New(`expected a multipart/form-data upload with a "file" field`)
	}
	for {
		part, err := reader.NextPart()
		if errors.Is(err, io.EOF) {
			return "", "", errors.New(`form field "file" is required`)
		}
		if err != nil {
			return "", "", errors.New("invalid multipart upload")
		}
		if part.FormName() != "file" || part.FileName() == "" {
			// Drain unexpected fields with a bound instead of letting an
			// endless text part keep the handler busy; the API only accepts
			// one "file" part.
			drained, drainErr := io.Copy(io.Discard, io.LimitReader(part, maxAppPackageFormFieldBytes+1))
			part.Close()
			if drainErr != nil {
				return "", "", errors.New("invalid multipart upload")
			}
			if drained > maxAppPackageFormFieldBytes {
				return "", "", fmt.Errorf("unexpected form field %q; upload the package as \"file\"", part.FormName())
			}
			continue
		}
		name := filepath.Base(part.FileName())
		if !strings.EqualFold(filepath.Ext(name), ext) {
			part.Close()
			return "", "", fmt.Errorf("expected a %s package, got %q", ext, name)
		}
		localPath, err := saveAppPackage(part, ext)
		part.Close()
		if err != nil {
			return "", "", err
		}
		return localPath, name, nil
	}
}

// cleanupStaleAppPackages removes packages left in the temp directory by a
// previous process. Tasks only live in memory, so a restart cannot install a
// queued package; without this they would accumulate forever. Recent files are
// left alone so an overlapping server cannot lose an upload in flight.
func cleanupStaleAppPackages() {
	dir := appPackageTempDir
	if dir == "" {
		dir = os.TempDir()
	}
	paths, err := filepath.Glob(filepath.Join(dir, "uiautodev-app-*"))
	if err != nil {
		return
	}
	cutoff := time.Now().Add(-staleAppPackageAge)
	for _, path := range paths {
		info, err := os.Stat(path)
		if err != nil || !info.Mode().IsRegular() || info.ModTime().After(cutoff) {
			continue
		}
		os.Remove(path)
	}
}

// saveAppPackage writes the upload to a temporary file with the platform
// extension, so the installer can validate a path it fully controls.
func saveAppPackage(src io.Reader, ext string) (string, error) {
	file, err := os.CreateTemp(appPackageTempDir, "uiautodev-app-*"+ext)
	if err != nil {
		return "", fmt.Errorf("create temporary package: %w", err)
	}
	path := file.Name()
	written, copyErr := io.Copy(file, io.LimitReader(src, maxAppPackageBytes+1))
	closeErr := file.Close()
	switch {
	case copyErr != nil:
		os.Remove(path)
		return "", fmt.Errorf("save uploaded package: %w", copyErr)
	case closeErr != nil:
		os.Remove(path)
		return "", fmt.Errorf("save uploaded package: %w", closeErr)
	case written > maxAppPackageBytes:
		os.Remove(path)
		return "", errAppPackageTooLarge
	case written == 0:
		os.Remove(path)
		return "", errors.New("package is empty")
	}
	return path, nil
}

func writeAppError(c echo.Context, err error) error {
	status := http.StatusBadRequest
	switch {
	case errors.Is(err, device.ErrAppManagementUnsupported):
		status = http.StatusNotImplemented
	case errors.Is(err, errAppPackageTooLarge):
		status = http.StatusRequestEntityTooLarge
	case errors.Is(err, errTooManyPending):
		status = http.StatusTooManyRequests
	case errors.Is(err, errAppPackageDownload):
		status = http.StatusBadGateway
	}
	return c.JSONPretty(status, APIResponse{Code: status, Message: err.Error()}, "  ")
}
