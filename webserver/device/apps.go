package device

import (
	"context"

	"github.com/uiautodev/uiautodev/webserver/device/internal/core"
)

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

// ContextAppController is implemented by app controllers that honor a caller
// context on blocking app operations.
type ContextAppController interface {
	ListAppsContext(ctx context.Context, scope AppScope) ([]string, error)
	StartAppContext(ctx context.Context, appID, activity string) (CurrentApp, error)
	StopAppContext(ctx context.Context, appID string) error
	CurrentAppContext(ctx context.Context) (CurrentApp, error)
}

// ListAppsContext lists apps, passing ctx to controllers that support it.
func ListAppsContext(ctx context.Context, controller AppController, scope AppScope) ([]string, error) {
	if c, ok := controller.(ContextAppController); ok {
		return c.ListAppsContext(ctx, scope)
	}
	if err := ctxErr(ctx); err != nil {
		return nil, err
	}
	return controller.ListApps(scope)
}

// StartAppContext starts an app, passing ctx to controllers that support it.
func StartAppContext(ctx context.Context, controller AppController, appID, activity string) (CurrentApp, error) {
	if c, ok := controller.(ContextAppController); ok {
		return c.StartAppContext(ctx, appID, activity)
	}
	if err := ctxErr(ctx); err != nil {
		return CurrentApp{}, err
	}
	return controller.StartApp(appID, activity)
}

// StopAppContext stops an app, passing ctx to controllers that support it.
func StopAppContext(ctx context.Context, controller AppController, appID string) error {
	if c, ok := controller.(ContextAppController); ok {
		return c.StopAppContext(ctx, appID)
	}
	if err := ctxErr(ctx); err != nil {
		return err
	}
	return controller.StopApp(appID)
}

// CurrentAppContext returns the foreground app, passing ctx to controllers that
// support it.
func CurrentAppContext(ctx context.Context, controller AppController) (CurrentApp, error) {
	if c, ok := controller.(ContextAppController); ok {
		return c.CurrentAppContext(ctx)
	}
	if err := ctxErr(ctx); err != nil {
		return CurrentApp{}, err
	}
	return controller.CurrentApp()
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
