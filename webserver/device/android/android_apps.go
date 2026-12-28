package android

import (
	"context"
	"fmt"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/codeskyblue/go-adbkit/adb"
	"github.com/uiautodev/uiautodev/webserver/device/internal/core"
)

// ListApps lists installed app IDs for the requested scope.
func (d *AndroidDevice) ListApps(scope core.AppScope) ([]string, error) {
	return d.ListAppsContext(context.Background(), scope)
}

// ListAppsContext lists installed app IDs for the requested scope bounded by
// ctx.
func (d *AndroidDevice) ListAppsContext(ctx context.Context, scope core.AppScope) ([]string, error) {
	command := "pm list packages"
	switch scope {
	case core.AppScopeUser:
		command += " -3"
	case core.AppScopeSystem:
		command += " -s"
	case core.AppScopeAll:
	default:
		return nil, fmt.Errorf("invalid app scope: %s", scope)
	}
	output, err := d.runShellContext(ctx, command, 10000)
	if err != nil {
		return nil, err
	}
	apps := core.ParseAndroidPackageList(output)
	sort.Strings(apps)
	return apps, nil
}

// StartApp starts appID, resolving its launcher activity when activity is empty.
func (d *AndroidDevice) StartApp(appID, activity string) (core.CurrentApp, error) {
	return d.StartAppContext(context.Background(), appID, activity)
}

// StartAppContext starts appID bounded by ctx.
func (d *AndroidDevice) StartAppContext(ctx context.Context, appID, activity string) (core.CurrentApp, error) {
	appID = strings.TrimSpace(appID)
	if !core.ValidAndroidAppID(appID) {
		return core.CurrentApp{}, fmt.Errorf("invalid app_id %q", appID)
	}
	activity = strings.TrimSpace(activity)
	if activity == "" {
		resolved, err := d.resolveAndroidActivityContext(ctx, appID)
		if err != nil {
			return core.CurrentApp{}, err
		}
		activity = resolved
	}
	component, activityName, err := core.AndroidComponent(appID, activity)
	if err != nil {
		return core.CurrentApp{}, err
	}
	output, err := d.runShellContext(ctx, "am start -n '"+component+"'", 10000)
	if err != nil {
		return core.CurrentApp{}, err
	}
	// am start exits successfully even when the activity cannot be launched,
	// so the command output is the only failure signal.
	if failure := core.AndroidLaunchFailure(output); failure != "" {
		return core.CurrentApp{}, fmt.Errorf("failed to start %s: %s", appID, failure)
	}
	return core.CurrentApp{AppID: appID, Activity: activityName}, nil
}

func (d *AndroidDevice) resolveAndroidActivity(appID string) (string, error) {
	return d.resolveAndroidActivityContext(context.Background(), appID)
}

func (d *AndroidDevice) resolveAndroidActivityContext(ctx context.Context, appID string) (string, error) {
	command := fmt.Sprintf(
		"cmd package resolve-activity --brief -a android.intent.action.MAIN -c android.intent.category.LAUNCHER %s",
		appID,
	)
	output, err := d.runShellContext(ctx, command, 10000)
	if err != nil {
		return "", err
	}
	if resolved := core.ParseAndroidResolvedActivity(output, appID); resolved != "" {
		return resolved, nil
	}
	return "", fmt.Errorf("failed to resolve main activity for %s; provide activity explicitly", appID)
}

// StopApp force-stops an app.
func (d *AndroidDevice) StopApp(appID string) error {
	return d.StopAppContext(context.Background(), appID)
}

// StopAppContext force-stops an app bounded by ctx.
func (d *AndroidDevice) StopAppContext(ctx context.Context, appID string) error {
	appID = strings.TrimSpace(appID)
	if !core.ValidAndroidAppID(appID) {
		return fmt.Errorf("invalid app_id %q", appID)
	}
	_, err := d.runShellContext(ctx, "am force-stop "+appID, 10000)
	return err
}

// uninstallAndroidApp runs `pm uninstall` and is a seam so tests can observe
// the command without a device.
var uninstallAndroidApp = func(d *AndroidDevice, appID string) (string, error) {
	return d.RunShell("pm uninstall "+appID, 30000)
}

// UninstallApp removes an installed app.
func (d *AndroidDevice) UninstallApp(appID string) error {
	appID = strings.TrimSpace(appID)
	if !core.ValidAndroidAppID(appID) {
		return fmt.Errorf("invalid app_id %q", appID)
	}
	output, err := uninstallAndroidApp(d, appID)
	if err != nil {
		return err
	}
	return core.ParseAndroidUninstallOutput(output, appID)
}

// installAndroidPackage is a variable so tests can observe the package path
// without a device.
var installAndroidPackage = func(device *adb.Device, apkPath string, onProgress adb.InstallProgressFunc) (bool, error) {
	return device.InstallWithProgress(apkPath, onProgress)
}

// androidInstallTimeout bounds one APK install. adbkit's Device.Install only
// does blocking transport reads, with no context and no socket deadline, so a
// hung device would keep the HTTP request and the upload temp file alive
// forever. It is a variable so tests can shorten it.
var androidInstallTimeout = core.AppInstallTimeout

// InstallApp installs an APK. adbkit streams the package with abb_exec when the
// device supports it and falls back to push plus `pm install` otherwise.
func (d *AndroidDevice) InstallApp(localPath string) error {
	return d.installApp(localPath, nil)
}

// InstallAppWithProgress installs an APK and reports how many package bytes
// have been streamed to the device. Bytes reaching the total does not mean the
// package manager finished; the install result is the returned error.
func (d *AndroidDevice) InstallAppWithProgress(localPath string, onProgress func(sent, total int64)) error {
	var progress adb.InstallProgressFunc
	if onProgress != nil {
		progress = func(p adb.InstallProgress) {
			onProgress(p.Sent, p.Total)
		}
	}
	return d.installApp(localPath, progress)
}

func (d *AndroidDevice) installApp(localPath string, onProgress adb.InstallProgressFunc) error {
	if err := core.ValidatePackageExtension(localPath, core.AndroidPackageExtension); err != nil {
		return err
	}
	type installResult struct {
		installed bool
		err       error
	}
	// Install cannot be cancelled, so the caller stops waiting on timeout and
	// leaves the goroutine to finish on its own. The buffered channel keeps it
	// from blocking when it eventually returns.
	install := installAndroidPackage
	done := make(chan installResult, 1)
	go func() {
		installed, err := install(d.getAdbkitDevice(), localPath, onProgress)
		done <- installResult{installed: installed, err: err}
	}()

	var installed bool
	timer := time.NewTimer(androidInstallTimeout)
	defer timer.Stop()
	select {
	case result := <-done:
		if result.err != nil {
			return result.err
		}
		installed = result.installed
	case <-timer.C:
		return fmt.Errorf(
			"adb install timed out after %s; the app may still be installing on the device",
			androidInstallTimeout,
		)
	}
	// adbkit reports a rejected package as (false, nil).
	if !installed {
		return fmt.Errorf("adb did not report a successful install of %s", filepath.Base(localPath))
	}
	return nil
}

// PackageExtension returns the installable Android package extension.
func (d *AndroidDevice) PackageExtension() string {
	return core.AndroidPackageExtension
}

// CurrentApp returns the foreground app and activity.
func (d *AndroidDevice) CurrentApp() (core.CurrentApp, error) {
	return d.CurrentAppContext(context.Background())
}

// CurrentAppContext returns the foreground app and activity bounded by ctx.
func (d *AndroidDevice) CurrentAppContext(ctx context.Context) (core.CurrentApp, error) {
	commands := []string{
		"dumpsys window windows | grep -E 'mCurrentFocus|mFocusedApp'",
		"dumpsys activity activities | grep -E 'mResumedActivity|ResumedActivity'",
	}
	for _, command := range commands {
		output, err := d.runShellContext(ctx, command, 5000)
		if err != nil {
			if ctxErr := ctx.Err(); ctxErr != nil {
				return core.CurrentApp{}, ctxErr
			}
			continue
		}
		if app, ok := core.ParseAndroidCurrentApp(output); ok {
			return app, nil
		}
	}
	return core.CurrentApp{}, fmt.Errorf("failed to determine current app")
}
