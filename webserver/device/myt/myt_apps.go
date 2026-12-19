package myt

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"cnb.cool/openmyt/myt-sdk-golang/rpa"
	"github.com/uiautodev/uiautodev/webserver/device/internal/core"
)

// ListApps lists installed app IDs for the requested scope.
func (d *MYTDevice) ListApps(scope core.AppScope) ([]string, error) {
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
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	out, code, err := d.runRPAShell(ctx, command)
	if err != nil {
		return nil, err
	}
	if code != 0 {
		return nil, fmt.Errorf("list myt apps exited with code %d: %s", code, strings.TrimSpace(out))
	}
	apps := core.ParseAndroidPackageList(out)
	sort.Strings(apps)
	return apps, nil
}

// StartApp starts an app, resolving its launcher activity when activity is
// empty.
func (d *MYTDevice) StartApp(appID, activity string) (core.CurrentApp, error) {
	appID = strings.TrimSpace(appID)
	if !core.ValidAndroidAppID(appID) {
		return core.CurrentApp{}, fmt.Errorf("invalid app_id %q", appID)
	}
	activity = strings.TrimSpace(activity)
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	var current core.CurrentApp
	err := d.withRPA(ctx, func(client rpa.RPA) error {
		if activity == "" {
			command := "cmd package resolve-activity --brief -a android.intent.action.MAIN -c android.intent.category.LAUNCHER " + mytShellQuote(appID)
			out, code, err := mytExecRPA(ctx, client, command)
			if err != nil {
				return err
			}
			if code != 0 {
				return fmt.Errorf("resolve main activity for %s failed: %s", appID, strings.TrimSpace(out))
			}
			resolved := core.ParseAndroidResolvedActivity(out, appID)
			if resolved == "" {
				return fmt.Errorf("failed to resolve main activity for %s; provide activity", appID)
			}
			activity = resolved
		}
		component, activityName, err := core.AndroidComponent(appID, activity)
		if err != nil {
			return err
		}
		out, code, err := mytExecRPA(ctx, client, "am start -n "+mytShellQuote(component))
		if err != nil {
			return err
		}
		if code != 0 {
			return fmt.Errorf("failed to start %s: %s", appID, strings.TrimSpace(out))
		}
		if failure := core.AndroidLaunchFailure(out); failure != "" {
			return fmt.Errorf("failed to start %s: %s", appID, failure)
		}
		current = core.CurrentApp{AppID: appID, Activity: activityName}
		return nil
	})
	return current, err
}

// StopApp force-stops an app.
func (d *MYTDevice) StopApp(appID string) error {
	appID = strings.TrimSpace(appID)
	if !core.ValidAndroidAppID(appID) {
		return fmt.Errorf("invalid app_id %q", appID)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	out, code, err := d.runRPAShell(ctx, "am force-stop "+mytShellQuote(appID))
	if err != nil {
		return err
	}
	if code != 0 {
		return fmt.Errorf("stop app %s failed: %s", appID, strings.TrimSpace(out))
	}
	return nil
}

// uninstallMYTApp runs `pm uninstall` on the cloud phone and is a seam so
// tests can observe the command without a device.
var uninstallMYTApp = func(d *MYTDevice, appID string) (string, int, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	return d.runRPAShell(ctx, "pm uninstall "+mytShellQuote(appID))
}

// UninstallApp uninstalls an app on the cloud phone.
func (d *MYTDevice) UninstallApp(appID string) error {
	appID = strings.TrimSpace(appID)
	if !core.ValidAndroidAppID(appID) {
		return fmt.Errorf("invalid app_id %q", appID)
	}
	out, code, err := uninstallMYTApp(d, appID)
	if err != nil {
		return err
	}
	if code != 0 {
		return fmt.Errorf("uninstall app %s failed: %s", appID, strings.TrimSpace(out))
	}
	return core.ParseAndroidUninstallOutput(out, appID)
}

// CurrentApp returns the foreground app and activity.
func (d *MYTDevice) CurrentApp() (core.CurrentApp, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	commands := []string{
		"dumpsys window | grep -E 'mCurrentFocus|mFocusedApp'",
		"dumpsys window windows | grep -E 'mCurrentFocus|mFocusedApp'",
		"dumpsys activity activities | grep -E 'mResumedActivity|ResumedActivity'",
	}
	var current core.CurrentApp
	found := false
	err := d.withRPA(ctx, func(client rpa.RPA) error {
		for _, command := range commands {
			out, code, err := mytExecRPA(ctx, client, command)
			if err != nil || code != 0 {
				continue
			}
			if app, ok := core.ParseAndroidCurrentApp(out); ok {
				current, found = app, true
				return nil
			}
		}
		return nil
	})
	if err != nil {
		return core.CurrentApp{}, err
	}
	if !found {
		return core.CurrentApp{}, fmt.Errorf("failed to determine current myt app")
	}
	return current, nil
}

func (d *MYTDevice) PackageExtension() string {
	return core.AndroidPackageExtension
}

func (d *MYTDevice) InstallApp(localPath string) error {
	return d.InstallAppWithProgress(localPath, nil)
}

// InstallAppWithProgress uploads the APK to the cloud phone, stages it under
// /data/local/tmp because package manager cannot read /sdcard FUSE files, runs
// `pm install -r` and cleans both temporary files. The cloud API's
// /installapks endpoint reports success for invalid packages, so it is not
// used.
func (d *MYTDevice) InstallAppWithProgress(localPath string, onProgress func(sent, total int64)) error {
	if err := core.ValidatePackageExtension(localPath, core.AndroidPackageExtension); err != nil {
		return err
	}
	info, err := os.Stat(localPath)
	if err != nil {
		return fmt.Errorf("stat package: %w", err)
	}
	if !info.Mode().IsRegular() {
		return fmt.Errorf("package %s is not a regular file", filepath.Base(localPath))
	}
	file, err := os.Open(localPath)
	if err != nil {
		return fmt.Errorf("open package: %w", err)
	}
	defer file.Close()

	tempName := fmt.Sprintf("uiautodev-install-%d.apk", time.Now().UnixNano())
	uploadedPath := "/sdcard/upload/" + tempName
	stagedPath := "/data/local/tmp/" + tempName
	defer d.removeMYTFiles(uploadedPath, stagedPath)

	uploadCtx, uploadCancel := context.WithTimeout(context.Background(), core.AppInstallTimeout)
	defer uploadCancel()
	if err := mytUploadStream(uploadCtx, d.machine.HostIP, d.machine.APIPort, tempName, file, info.Size(), onProgress); err != nil {
		return err
	}

	ctx, cancel := context.WithTimeout(context.Background(), core.AppInstallTimeout)
	defer cancel()
	return d.withRPA(ctx, func(client rpa.RPA) error {
		copyCmd := "mkdir -p -- /data/local/tmp && cp -f -- " + mytShellQuote(uploadedPath) + " " + mytShellQuote(stagedPath)
		out, code, err := mytExecRPA(ctx, client, copyCmd)
		if err != nil {
			return err
		}
		if code != 0 {
			return fmt.Errorf("stage APK on myt cloud phone failed: %s", strings.TrimSpace(out))
		}
		out, code, err = mytExecRPA(ctx, client, "pm install -r "+mytShellQuote(stagedPath))
		if err != nil {
			return err
		}
		if code != 0 {
			return fmt.Errorf("pm install failed (exit %d): %s", code, strings.TrimSpace(out))
		}
		lower := strings.ToLower(out)
		if strings.Contains(lower, "failure") || strings.Contains(lower, "exception") {
			return fmt.Errorf("pm install failed: %s", strings.TrimSpace(out))
		}
		return nil
	})
}

func (d *MYTDevice) removeMYTFiles(paths ...string) {
	if len(paths) == 0 {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	_ = d.withRPA(ctx, func(client rpa.RPA) error {
		quoted := make([]string, 0, len(paths))
		for _, path := range paths {
			quoted = append(quoted, mytShellQuote(path))
		}
		_, _, _ = mytExecRPA(ctx, client, "rm -f -- "+strings.Join(quoted, " "))
		return nil
	})
}
