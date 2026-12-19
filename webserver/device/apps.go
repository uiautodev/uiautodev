package device

import "github.com/uiautodev/uiautodev/webserver/device/internal/core"

const (
	AndroidPackageExtension = core.AndroidPackageExtension
	IOSPackageExtension     = core.IOSPackageExtension
	HarmonyPackageExtension = core.HarmonyPackageExtension
)

type AppScope = core.AppScope
type CurrentApp = core.CurrentApp

const (
	AppScopeUser   = core.AppScopeUser
	AppScopeSystem = core.AppScopeSystem
	AppScopeAll    = core.AppScopeAll
)

// AppController is implemented by platforms that support app management.
type AppController interface {
	ListApps(scope AppScope) ([]string, error)
	StartApp(appID, activity string) (CurrentApp, error)
	StopApp(appID string) error
	UninstallApp(appID string) error
	CurrentApp() (CurrentApp, error)
	// InstallApp installs the local package at localPath. Device-side failures
	// such as a rejected package are reported as errors.
	InstallApp(localPath string) error
	// PackageExtension returns the local package extension InstallApp accepts.
	PackageExtension() string
}

// ProgressAppInstaller is implemented by app controllers that can report how
// many package bytes have been streamed to the device.
type ProgressAppInstaller interface {
	InstallAppWithProgress(localPath string, onProgress func(sent, total int64)) error
}

var (
	ErrAppManagementUnsupported = core.ErrAppManagementUnsupported
	ParseAppScope               = core.ParseAppScope
)

// InstallAppWithProgress installs through the controller's progress-aware path
// when it has one and falls back to the blocking installer otherwise.
func InstallAppWithProgress(controller AppController, localPath string, onProgress func(sent, total int64)) error {
	if progress, ok := controller.(ProgressAppInstaller); ok {
		return progress.InstallAppWithProgress(localPath, onProgress)
	}
	return controller.InstallApp(localPath)
}

// GetAppController returns the app controller for a device, when supported.
func GetAppController(deviceID string) (*DeviceWrapper, AppController, error) {
	d, err := NewDevice(deviceID)
	if err != nil {
		return nil, nil, err
	}
	controller, ok := d.Device.(AppController)
	if !ok {
		return d, nil, ErrAppManagementUnsupported
	}
	return d, controller, nil
}
