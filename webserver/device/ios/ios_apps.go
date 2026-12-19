package ios

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"regexp"
	"sort"
	"strings"
	"time"

	"github.com/pkg/errors"
	"github.com/uiautodev/uiautodev/webserver/device/internal/core"
	"github.com/uiautodev/uiautodev/webserver/device/internal/executil"
	"github.com/uiautodev/uiautodev/webserver/device/ios/iosnative"
)

var iosBundleIDPattern = regexp.MustCompile(`^[A-Za-z0-9_.-]+$`)

// currentAppFromNative converts the iosnative app payload to the device type.
func currentAppFromNative(app iosnative.CurrentApp) core.CurrentApp {
	return core.CurrentApp{AppID: app.AppID, Activity: app.Activity}
}

// ListApps lists installed app bundle IDs. vphone machines use the machine
// socket; real devices use the go-ios CLI; simulators use `simctl listapps`.
func (d *IOSDevice) ListApps(scope core.AppScope) ([]string, error) {
	if d.vphone {
		return d.vphoneListApps(scope)
	}
	if d.simulator {
		return d.listSimulatorApps(scope)
	}
	iosBin, err := IOSPath()
	if err != nil {
		return nil, err
	}
	args := []string{"apps", "--udid", d.udid}
	switch scope {
	case core.AppScopeUser:
		args = append(args, "--list")
	case core.AppScopeSystem:
		args = append(args, "--system", "--list")
	case core.AppScopeAll:
		args = append(args, "--all", "--list")
	default:
		return nil, fmt.Errorf("invalid app scope: %s", scope)
	}
	output, err := executil.NewCommand(iosBin, args...).CombinedOutput()
	if err != nil {
		return nil, errors.Wrapf(err, "list iOS apps: %s", strings.TrimSpace(string(output)))
	}
	apps := parseIOSAppList(string(output))
	sort.Strings(apps)
	return apps, nil
}

func parseIOSAppList(output string) []string {
	seen := make(map[string]bool)
	apps := make([]string, 0)
	for _, line := range strings.Split(output, "\n") {
		fields := strings.Fields(strings.TrimSpace(line))
		if len(fields) == 0 || !iosBundleIDPattern.MatchString(fields[0]) {
			continue
		}
		if seen[fields[0]] {
			continue
		}
		seen[fields[0]] = true
		apps = append(apps, fields[0])
	}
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

// uninstallIOSApp runs the go-ios helper. It is a variable so tests can
// observe the bundle id without touching a device.
var uninstallIOSApp = func(udid, bundleID string) error {
	iosBin, err := IOSPath()
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	output, err := executil.NewCommandContext(ctx, iosBin, "uninstall", bundleID, "--udid="+udid).CombinedOutput()
	if err != nil {
		return errors.Wrapf(err, "uninstall iOS app: %s", strings.TrimSpace(string(output)))
	}
	return nil
}

// UninstallApp uninstalls an iOS app through the machine socket, the go-ios
// helper or simctl.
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

// installIOSPackage runs the go-ios helper. The helper is large and downloaded
// lazily, so it is a variable that tests replace instead of touching the
// network.
var installIOSPackage = func(udid, ipaPath string) error {
	iosBin, err := IOSPath()
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(context.Background(), core.AppInstallTimeout)
	defer cancel()
	output, err := executil.NewCommandContext(ctx, iosBin, "install", "--path="+ipaPath, "--udid="+udid).CombinedOutput()
	if err != nil {
		return errors.Wrapf(err, "install iOS app: %s", strings.TrimSpace(string(output)))
	}
	return nil
}

// InstallApp installs an IPA. vphone machines upload it over the machine
// socket; physical devices use the go-ios helper.
func (d *IOSDevice) InstallApp(localPath string) error {
	return d.InstallAppWithProgress(localPath, nil)
}

// InstallAppWithProgress installs an IPA and reports upload bytes for vphone
// machines through the vphone-vm host API when it is available. Physical
// devices use the go-ios helper, which streams without callbacks.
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
