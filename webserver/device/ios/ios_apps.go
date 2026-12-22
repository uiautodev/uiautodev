package ios

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"regexp"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/danielpaulus/go-ios/ios"
	"github.com/danielpaulus/go-ios/ios/installationproxy"
	"github.com/danielpaulus/go-ios/ios/zipconduit"
	"github.com/pkg/errors"
	"github.com/uiautodev/uiautodev/webserver/device/internal/core"
	"github.com/uiautodev/uiautodev/webserver/device/ios/iosnative"
)

var iosBundleIDPattern = regexp.MustCompile(`^[A-Za-z0-9_.-]+$`)

type iosInstallConnection interface {
	SendFile(string) error
	Close() error
}

type iosInstallationService interface {
	Uninstall(string) error
	Close()
}

var (
	iosDeviceForApps = ios.GetDevice
	newIOSZipConduit = func(device ios.DeviceEntry) (iosInstallConnection, error) {
		conn, err := zipconduit.New(device)
		if err != nil {
			return nil, err
		}
		return conn, nil
	}
	newIOSInstallationProxy = func(device ios.DeviceEntry) (iosInstallationService, error) {
		svc, err := installationproxy.New(device)
		if err != nil {
			return nil, err
		}
		return svc, nil
	}
	iosInstallTimeout   = core.AppInstallTimeout
	iosUninstallTimeout = time.Minute
	iosAppCloseWait     = 5 * time.Second
)

func validateIOSAppScope(scope core.AppScope) error {
	switch scope {
	case core.AppScopeUser, core.AppScopeSystem, core.AppScopeAll:
		return nil
	default:
		return fmt.Errorf("invalid app scope: %s", scope)
	}
}

// runIOSAppOperation runs op in a goroutine with the whole device lookup,
// service connection and transfer bounded by ctx. On timeout it closes the
// registered connection and waits for the worker to exit before returning.
func runIOSAppOperation(ctx context.Context, action string, op func(setCloser func(func())) error) error {
	done := make(chan error, 1)
	var mu sync.Mutex
	var closer func()
	go func() {
		done <- op(func(closeFn func()) {
			mu.Lock()
			closer = closeFn
			mu.Unlock()
		})
	}()
	select {
	case err := <-done:
		return err
	case <-ctx.Done():
		mu.Lock()
		closeFn := closer
		mu.Unlock()
		if closeFn != nil {
			closeFn()
		}
		select {
		case <-done:
		case <-time.After(iosAppCloseWait):
			slog.Warn("iOS app operation did not exit after closing its connection", "action", action, "error", ctx.Err())
		}
		return errors.Wrapf(ctx.Err(), "%s: timed out", action)
	}
}

// currentAppFromNative converts the iosnative app payload to the device type.
func currentAppFromNative(app iosnative.CurrentApp) core.CurrentApp {
	return core.CurrentApp{AppID: app.AppID, Activity: app.Activity}
}

// ListApps lists installed app bundle IDs. vphone machines use the machine
// socket; real devices use installationproxy; simulators use `simctl listapps`.
func (d *IOSDevice) ListApps(scope core.AppScope) ([]string, error) {
	if d.vphone {
		return d.vphoneListApps(scope)
	}
	if d.simulator {
		return d.listSimulatorApps(scope)
	}
	if err := validateIOSAppScope(scope); err != nil {
		return nil, err
	}

	device, err := iosDeviceForApps(d.udid)
	if err != nil {
		return nil, errors.Wrapf(err, "list iOS apps: device %s", d.udid)
	}
	svc, err := installationproxy.New(device)
	if err != nil {
		return nil, errors.Wrap(err, "list iOS apps: connect to installationproxy")
	}
	defer svc.Close()

	var infos []installationproxy.AppInfo
	switch scope {
	case core.AppScopeUser:
		infos, err = svc.BrowseUserApps()
	case core.AppScopeSystem:
		infos, err = svc.BrowseSystemApps()
	case core.AppScopeAll:
		infos, err = svc.BrowseAllApps()
	}
	if err != nil {
		return nil, errors.Wrap(err, "list iOS apps")
	}
	return iosAppBundleIDs(infos), nil
}

func iosAppBundleIDs(infos []installationproxy.AppInfo) []string {
	seen := make(map[string]bool, len(infos))
	apps := make([]string, 0, len(infos))
	for _, info := range infos {
		id := strings.TrimSpace(info.CFBundleIdentifier())
		if id == "" || !iosBundleIDPattern.MatchString(id) || seen[id] {
			continue
		}
		seen[id] = true
		apps = append(apps, id)
	}
	sort.Strings(apps)
	return apps
}

// StartApp launches an iOS app through the machine socket, WDA or the
// simulator runner.
func (d *IOSDevice) StartApp(appID, _ string) (core.CurrentApp, error) {
	appID = strings.TrimSpace(appID)
	if !iosBundleIDPattern.MatchString(appID) {
		return core.CurrentApp{}, fmt.Errorf("invalid app_id %q", appID)
	}
	if err := d.EnsureWDA(); err != nil {
		return core.CurrentApp{}, err
	}
	if d.usesIOSNativeControl() {
		ctl, err := d.requireNativeControl()
		if err != nil {
			return core.CurrentApp{}, err
		}
		app, err := ctl.StartApp(appID)
		if err != nil {
			return core.CurrentApp{}, err
		}
		return currentAppFromNative(app), nil
	}
	if d.vphone {
		return d.vphoneStartApp(appID)
	}
	if d.simulator {
		if err := d.devicekit.LaunchApp(appID); err != nil {
			return core.CurrentApp{}, err
		}
		return core.CurrentApp{AppID: appID}, nil
	}
	if err := d.wdaClient.LaunchApp(appID); err != nil {
		return core.CurrentApp{}, err
	}
	return core.CurrentApp{AppID: appID}, nil
}

// StopApp terminates an iOS app through the machine socket, WDA or the
// simulator runner.
func (d *IOSDevice) StopApp(appID string) error {
	appID = strings.TrimSpace(appID)
	if !iosBundleIDPattern.MatchString(appID) {
		return fmt.Errorf("invalid app_id %q", appID)
	}
	if err := d.EnsureWDA(); err != nil {
		return err
	}
	if d.usesIOSNativeControl() {
		ctl, err := d.requireNativeControl()
		if err != nil {
			return err
		}
		return ctl.StopApp(appID)
	}
	if d.vphone {
		return d.vphoneStopApp(appID)
	}
	if d.simulator {
		return d.devicekit.TerminateApp(appID)
	}
	return d.wdaClient.TerminateApp(appID)
}

// uninstallIOSApp uninstalls through installationproxy. It is a variable so
// tests can observe the bundle id without touching a device.
var uninstallIOSApp = func(udid, bundleID string) error {
	ctx, cancel := context.WithTimeout(context.Background(), iosUninstallTimeout)
	defer cancel()
	return runIOSAppOperation(ctx, "uninstall iOS app", func(setCloser func(func())) error {
		device, err := iosDeviceForApps(udid)
		if err != nil {
			return errors.Wrapf(err, "uninstall iOS app: device %s", udid)
		}
		svc, err := newIOSInstallationProxy(device)
		if err != nil {
			return errors.Wrap(err, "uninstall iOS app: connect to installationproxy")
		}
		defer svc.Close()
		setCloser(svc.Close)
		if err := ctx.Err(); err != nil {
			return errors.Wrapf(err, "uninstall iOS app: timed out")
		}
		if err := svc.Uninstall(bundleID); err != nil {
			return errors.Wrap(err, "uninstall iOS app")
		}
		return nil
	})
}

// UninstallApp uninstalls an iOS app through the machine socket,
// installationproxy or simctl.
func (d *IOSDevice) UninstallApp(appID string) error {
	appID = strings.TrimSpace(appID)
	if !iosBundleIDPattern.MatchString(appID) {
		return fmt.Errorf("invalid app_id %q", appID)
	}
	if d.vphone {
		return d.vphoneUninstallApp(appID)
	}
	if d.simulator {
		ctx, cancel := context.WithTimeout(context.Background(), simulatorToolTimeout)
		defer cancel()
		if _, err := runSimctl(ctx, "uninstall", d.udid, appID); err != nil {
			return errors.Wrap(err, "uninstall simulator app")
		}
		return nil
	}
	return uninstallIOSApp(d.udid, appID)
}

// CurrentApp returns the foreground iOS app through the machine socket, WDA or
// the simulator runner.
func (d *IOSDevice) CurrentApp() (core.CurrentApp, error) {
	if err := d.EnsureWDA(); err != nil {
		return core.CurrentApp{}, err
	}
	if d.usesIOSNativeControl() {
		ctl, err := d.requireNativeControl()
		if err != nil {
			return core.CurrentApp{}, err
		}
		app, err := ctl.CurrentApp()
		if err != nil {
			return core.CurrentApp{}, err
		}
		return currentAppFromNative(app), nil
	}
	if d.vphone {
		return d.vphoneCurrentApp()
	}
	var info WDAAppInfo
	var err error
	if d.simulator {
		info, err = d.devicekit.ForegroundApp()
	} else {
		info, err = d.wdaClient.ActiveAppInfo()
	}
	if err != nil {
		return core.CurrentApp{}, err
	}
	if strings.TrimSpace(info.BundleID) == "" {
		return core.CurrentApp{}, fmt.Errorf("WDA did not report an active app")
	}
	return core.CurrentApp{AppID: info.BundleID}, nil
}

// installIOSPackage installs through zipconduit. It is a variable so tests can
// observe the bundle path without touching a device.
var installIOSPackage = func(udid, ipaPath string) error {
	ctx, cancel := context.WithTimeout(context.Background(), iosInstallTimeout)
	defer cancel()
	return runIOSAppOperation(ctx, "install iOS app", func(setCloser func(func())) error {
		device, err := iosDeviceForApps(udid)
		if err != nil {
			return errors.Wrapf(err, "install iOS app: device %s", udid)
		}
		conn, err := newIOSZipConduit(device)
		if err != nil {
			return errors.Wrap(err, "install iOS app: connect to zipconduit")
		}
		defer conn.Close()
		setCloser(func() { _ = conn.Close() })
		if err := ctx.Err(); err != nil {
			return errors.Wrapf(err, "install iOS app: timed out")
		}
		if err := conn.SendFile(ipaPath); err != nil {
			return errors.Wrap(err, "install iOS app")
		}
		return nil
	})
}

// InstallApp installs an IPA. vphone machines upload it over the machine
// socket; physical devices use zipconduit.
func (d *IOSDevice) InstallApp(localPath string) error {
	return d.InstallAppWithProgress(localPath, nil)
}

// InstallAppWithProgress installs an IPA and reports upload bytes for vphone
// machines through the vphone-vm host API when it is available. Physical
// devices use zipconduit, which streams without callbacks.
func (d *IOSDevice) InstallAppWithProgress(localPath string, onProgress func(sent, total int64)) error {
	if err := core.ValidatePackageExtension(localPath, core.IOSPackageExtension); err != nil {
		return err
	}
	if d.vphone {
		return d.vphoneInstallAppWithProgress(localPath, onProgress)
	}
	return installIOSPackage(d.udid, localPath)
}

// PackageExtension returns the installable iOS package extension.
func (d *IOSDevice) PackageExtension() string {
	return core.IOSPackageExtension
}

// WDAAppInfo is the active app payload returned by WDA.
type WDAAppInfo struct {
	BundleID string `json:"bundleId"`
	Name     string `json:"name,omitempty"`
}

// LaunchApp launches a bundle through WDA.
func (c *WDAClient) LaunchApp(bundleID string) error {
	return c.postAppAction("/wda/apps/launch", map[string]string{"bundleId": bundleID}, "launch app")
}

// TerminateApp terminates a bundle through WDA.
func (c *WDAClient) TerminateApp(bundleID string) error {
	return c.postAppAction("/wda/apps/terminate", map[string]string{"bundleId": bundleID}, "terminate app")
}

// ActiveAppInfo returns the foreground app reported by WDA.
func (c *WDAClient) ActiveAppInfo() (WDAAppInfo, error) {
	info, err := c.getAppInfo("/wda/activeAppInfo")
	if err == nil {
		return info, nil
	}
	endpoint, sessionErr := c.sessionEndpoint("/wda/activeAppInfo")
	if sessionErr != nil {
		return WDAAppInfo{}, err
	}
	return c.getAppInfoURL(endpoint)
}

func (c *WDAClient) postAppAction(path string, payload any, action string) error {
	body, err := json.Marshal(payload)
	if err != nil {
		return errors.Wrap(err, action)
	}
	err = c.executeAction(c.baseURL+path, body, action)
	if err == nil {
		return nil
	}
	// Older WDA builds expose these actions under a session.
	if !strings.Contains(err.Error(), "HTTP 404") {
		return err
	}
	endpoint, sessionErr := c.sessionEndpoint(path)
	if sessionErr != nil {
		return err
	}
	return c.executeAction(endpoint, body, action)
}

func (c *WDAClient) getAppInfo(path string) (WDAAppInfo, error) {
	return c.getAppInfoURL(c.baseURL + path)
}

func (c *WDAClient) getAppInfoURL(endpoint string) (WDAAppInfo, error) {
	resp, err := c.httpClient.Get(endpoint)
	if err != nil {
		return WDAAppInfo{}, errors.Wrap(err, "get active app")
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(resp.Body)
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return WDAAppInfo{}, fmt.Errorf("get active app failed: HTTP %d: %s", resp.StatusCode, strings.TrimSpace(string(body)))
	}
	var response struct {
		Value struct {
			WDAAppInfo
			Error   string `json:"error"`
			Message string `json:"message"`
		} `json:"value"`
	}
	if err := json.Unmarshal(body, &response); err != nil {
		return WDAAppInfo{}, errors.Wrap(err, "decode active app")
	}
	if response.Value.Error != "" {
		return WDAAppInfo{}, fmt.Errorf("get active app failed: %s: %s", response.Value.Error, response.Value.Message)
	}
	return response.Value.WDAAppInfo, nil
}
