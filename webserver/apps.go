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
	"sync"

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

// maxAppPackageInstalls bounds how many uploads install at the same time, so a
// few clients cannot fill the temporary disk. It is a variable so tests can
// shrink it.
var maxAppPackageInstalls = 2

// appPackageTempDir overrides os.TempDir for uploaded packages. Tests point it
// at t.TempDir to assert that temporary files are cleaned up.
var appPackageTempDir = ""

// appControllerLookup resolves the app controller for a device. It is a
// variable so tests can exercise the upload handler without a real device.
var appControllerLookup = device.GetAppController

var (
	errAppPackageTooLarge = errors.New("app package is too large")
	errAppInstallBusy     = errors.New("an app install is already running for this device")
	errAppInstallLimited  = errors.New("too many app installs are running; retry later")
)

// appInstallGate caps concurrent installs globally and to one per device. The
// per-device cap also keeps adbkit's push fallback from two uploads racing on
// the same /data/local/tmp/install.apk path.
type appInstallGate struct {
	mu      sync.Mutex
	total   int
	devices map[string]struct{}
}

func newAppInstallGate() *appInstallGate {
	return &appInstallGate{devices: make(map[string]struct{})}
}

// acquire reserves an install slot without waiting; after an upload is open,
// queueing it behind another install would only hold the request body and the
// connection. The returned function releases the slot.
func (g *appInstallGate) acquire(deviceID string) (func(), error) {
	g.mu.Lock()
	defer g.mu.Unlock()
	if _, ok := g.devices[deviceID]; ok {
		return nil, errAppInstallBusy
	}
	if g.total >= maxAppPackageInstalls {
		return nil, errAppInstallLimited
	}
	g.total++
	g.devices[deviceID] = struct{}{}
	return func() {
		g.mu.Lock()
		defer g.mu.Unlock()
		g.total--
		delete(g.devices, deviceID)
	}, nil
}

var appInstalls = newAppInstallGate()

// Lists installed apps on the device.
//
// Request: query `scope`: `user` (default), `system` or `all`
// Params: query scope: string enum(user,system,all) "Installed app scope (default user)."
// Response: APIResponse{data: {apps: []string}}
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
// Request: JSON {activity?: string}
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
		Activity string `json:"activity,omitempty"`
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
// Response: APIResponse{data: {app_id: string}}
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

// Uploads a device package and installs it.
//
// Request: multipart/form-data with the package in the `file` field (apk, hap or ipa)
// Response: APIResponse<{file_name: string, installed: boolean}>
func appInstallHandler(c echo.Context) error {
	deviceID := c.Param("device_id")
	_, controller, err := appControllerLookup(deviceID)
	if err != nil {
		return writeAppError(c, err)
	}
	// Reject a body that cannot fit before writing anything to disk; the
	// stream limit below still catches a chunked upload without a length.
	if length := c.Request().ContentLength; length > maxAppPackageBytes+appPackageRequestSlack {
		return writeAppError(c, errAppPackageTooLarge)
	}
	release, err := appInstalls.acquire(deviceID)
	if err != nil {
		return writeAppError(c, err)
	}
	defer release()

	ext := controller.PackageExtension()
	localPath, name, err := receiveAppPackage(c, ext)
	if err != nil {
		return writeAppError(c, err)
	}
	defer os.Remove(localPath)

	if err := controller.InstallApp(localPath); err != nil {
		return writeAppError(c, err)
	}
	return c.JSONPretty(http.StatusOK, APIResponse{
		Code:    0,
		Message: "ok",
		Data:    map[string]any{"file_name": name, "installed": true},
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

// InstallAppPath installs a package that MatchAppPackage already validated. It
// shares the upload handler's install gate so a drop cannot race another
// install for the same device. onStart, if set, runs after the gate is held and
// right before the install, so callers only report progress for a slot they
// actually own.
func InstallAppPath(deviceID, localPath string, onStart func()) error {
	_, controller, err := appControllerLookup(deviceID)
	if err != nil {
		return err
	}
	release, err := appInstalls.acquire(deviceID)
	if err != nil {
		return err
	}
	defer release()

	if onStart != nil {
		onStart()
	}
	return controller.InstallApp(localPath)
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
		return "", errors.New("uploaded package is empty")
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
	case errors.Is(err, errAppInstallBusy):
		status = http.StatusConflict
	case errors.Is(err, errAppInstallLimited):
		status = http.StatusTooManyRequests
	}
	return c.JSONPretty(status, APIResponse{Code: status, Message: err.Error()}, "  ")
}
