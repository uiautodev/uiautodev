package device

import (
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"time"

	"github.com/codeskyblue/go-adbkit/adb"
)

var (
	androidAppIDPattern     = regexp.MustCompile(`^(?:android|[A-Za-z0-9_]+(?:\.[A-Za-z0-9_]+)+)$`)
	androidActivityPattern  = regexp.MustCompile(`^[A-Za-z0-9_.$]+$`)
	androidComponentPattern = regexp.MustCompile(`([A-Za-z0-9_.$]+)/([A-Za-z0-9_.$]+)`)
	androidCurrentLines     = []string{"mCurrentFocus", "mFocusedApp", "mResumedActivity", "ResumedActivity"}
)

// ListApps lists installed app IDs for the requested scope.
func (d *AndroidDevice) ListApps(scope AppScope) ([]string, error) {
	command := "pm list packages"
	switch scope {
	case AppScopeUser:
		command += " -3"
	case AppScopeSystem:
		command += " -s"
	case AppScopeAll:
	default:
		return nil, fmt.Errorf("invalid app scope: %s", scope)
	}
	output, err := d.RunShell(command, 10000)
	if err != nil {
		return nil, err
	}
	apps := parseAndroidPackageList(output)
	sort.Strings(apps)
	return apps, nil
}

func parseAndroidPackageList(output string) []string {
	seen := make(map[string]bool)
	apps := make([]string, 0)
	for _, line := range strings.Split(output, "\n") {
		line = strings.TrimSpace(line)
		line = strings.TrimPrefix(line, "package:")
		if line == "" || strings.ContainsAny(line, " \t") || !androidAppIDPattern.MatchString(line) {
			continue
		}
		if seen[line] {
			continue
		}
		seen[line] = true
		apps = append(apps, line)
	}
	return apps
}

// StartApp starts appID, resolving its launcher activity when activity is empty.
func (d *AndroidDevice) StartApp(appID, activity string) (CurrentApp, error) {
	appID = strings.TrimSpace(appID)
	if !androidAppIDPattern.MatchString(appID) {
		return CurrentApp{}, fmt.Errorf("invalid app_id %q", appID)
	}
	activity = strings.TrimSpace(activity)
	if activity == "" {
		resolved, err := d.resolveAndroidActivity(appID)
		if err != nil {
			return CurrentApp{}, err
		}
		activity = resolved
	}
	component, activityName, err := androidComponent(appID, activity)
	if err != nil {
		return CurrentApp{}, err
	}
	output, err := d.RunShell("am start -n '"+component+"'", 10000)
	if err != nil {
		return CurrentApp{}, err
	}
	// am start exits successfully even when the activity cannot be launched,
	// so the command output is the only failure signal.
	if failure := androidLaunchFailure(output); failure != "" {
		return CurrentApp{}, fmt.Errorf("failed to start %s: %s", appID, failure)
	}
	return CurrentApp{AppID: appID, Activity: activityName}, nil
}

// androidLaunchFailure returns the trimmed output when `am start` reported a
// command-level failure such as a missing activity or a security exception.
func androidLaunchFailure(output string) string {
	trimmed := strings.TrimSpace(output)
	switch {
	case strings.Contains(trimmed, "Error:"),
		strings.Contains(trimmed, "Error type"),
		strings.Contains(trimmed, "Exception occurred while executing"):
		return trimmed
	default:
		return ""
	}
}

func (d *AndroidDevice) resolveAndroidActivity(appID string) (string, error) {
	command := fmt.Sprintf(
		"cmd package resolve-activity --brief -a android.intent.action.MAIN -c android.intent.category.LAUNCHER %s",
		appID,
	)
	output, err := d.RunShell(command, 10000)
	if err != nil {
		return "", err
	}
	if resolved := parseAndroidResolvedActivity(output, appID); resolved != "" {
		return resolved, nil
	}
	return "", fmt.Errorf("failed to resolve main activity for %s; provide activity explicitly", appID)
}

func parseAndroidResolvedActivity(output, appID string) string {
	for _, match := range androidComponentPattern.FindAllStringSubmatch(output, -1) {
		if match[1] == appID {
			return match[2]
		}
	}
	return ""
}

func androidComponent(appID, activity string) (string, string, error) {
	if strings.Contains(activity, "/") {
		parts := strings.SplitN(activity, "/", 2)
		if parts[0] != appID || !androidActivityPattern.MatchString(parts[1]) {
			return "", "", fmt.Errorf("invalid activity %q for %s", activity, appID)
		}
		return parts[0] + "/" + parts[1], parts[1], nil
	}
	if !androidActivityPattern.MatchString(activity) {
		return "", "", fmt.Errorf("invalid activity %q", activity)
	}
	return appID + "/" + activity, activity, nil
}

// StopApp force-stops an app.
func (d *AndroidDevice) StopApp(appID string) error {
	appID = strings.TrimSpace(appID)
	if !androidAppIDPattern.MatchString(appID) {
		return fmt.Errorf("invalid app_id %q", appID)
	}
	_, err := d.RunShell("am force-stop "+appID, 10000)
	return err
}

// newAndroidInstallTransport is a variable so tests can provide a transport
// without a device.
var newAndroidInstallTransport = func(device *adb.Device) (*adb.Transport, error) {
	return device.Transport()
}

// androidSupportsAbbExec is a variable so tests can exercise the install
// strategy split without a device.
var androidSupportsAbbExec = func(device *adb.Device) (bool, error) {
	return device.HasFeature("abb_exec")
}

// installAndroidPackageFallback is adbkit's push plus `pm install` path, for
// devices without the abb_exec service. It is a variable so tests can observe
// the branch without a device.
var installAndroidPackageFallback = func(device *adb.Device, apkPath string) (bool, error) {
	return device.Install(apkPath)
}

// installAndroidPackage is a variable so tests can observe the package path
// without a device.
var installAndroidPackage = func(device *adb.Device, apkPath string) (bool, error) {
	hasAbbExec, err := androidSupportsAbbExec(device)
	if err == nil && hasAbbExec {
		return installAndroidPackageStreamed(device, apkPath)
	}
	return installAndroidPackageFallback(device, apkPath)
}

// installAndroidPackageStreamed installs an APK through abb_exec. adbkit
// v0.4.0 joins abb_exec arguments with spaces, but the service expects NUL
// separators, so every Android 11+ install ended with "Success" on the device
// while adbkit reported false. Build the command here until adbkit is fixed.
func installAndroidPackageStreamed(device *adb.Device, apkPath string) (bool, error) {
	file, err := os.Open(apkPath)
	if err != nil {
		return false, err
	}
	defer file.Close()
	info, err := file.Stat()
	if err != nil {
		return false, err
	}

	transport, err := newAndroidInstallTransport(device)
	if err != nil {
		return false, err
	}
	defer transport.Close()
	if err := transport.SetDeadline(time.Now().Add(androidInstallTimeout)); err != nil {
		return false, fmt.Errorf("set install deadline: %w", err)
	}

	args := []string{"package", "install", "-S", fmt.Sprintf("%d", info.Size())}
	command := "abb_exec:" + strings.Join(args, "\x00")
	if _, err := fmt.Fprintf(transport, "%04x%s", len(command), command); err != nil {
		return false, fmt.Errorf("start abb_exec install: %w", err)
	}
	if err := transport.ValidateOkayStatus(); err != nil {
		return false, fmt.Errorf("start abb_exec install: %w", err)
	}
	if _, err := io.Copy(transport, file); err != nil {
		return false, fmt.Errorf("stream package to device: %w", err)
	}
	output, err := io.ReadAll(transport)
	if err != nil {
		return false, fmt.Errorf("read install result: %w", err)
	}
	if !strings.Contains(string(output), "Success") {
		message := strings.TrimSpace(string(output))
		if message == "" {
			message = "no output from device"
		}
		return false, fmt.Errorf("device rejected install: %s", message)
	}
	return true, nil
}

// androidInstallTimeout bounds one APK install. adbkit's Device.Install only
// does blocking transport reads, with no context and no socket deadline, so a
// hung device would keep the HTTP request and the upload temp file alive
// forever. It is a variable so tests can shorten it.
var androidInstallTimeout = appInstallTimeout

// InstallApp installs an APK. adbkit streams the package with abb_exec when the
// device supports it and falls back to push plus `pm install` otherwise.
func (d *AndroidDevice) InstallApp(localPath string) error {
	if err := validatePackageExtension(localPath, AndroidPackageExtension); err != nil {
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
		installed, err := install(d.getAdbkitDevice(), localPath)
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
	return AndroidPackageExtension
}

// CurrentApp returns the foreground app and activity.
func (d *AndroidDevice) CurrentApp() (CurrentApp, error) {
	commands := []string{
		"dumpsys window windows | grep -E 'mCurrentFocus|mFocusedApp'",
		"dumpsys activity activities | grep -E 'mResumedActivity|ResumedActivity'",
	}
	for _, command := range commands {
		output, err := d.RunShell(command, 5000)
		if err != nil {
			continue
		}
		if app, ok := parseAndroidCurrentApp(output); ok {
			return app, nil
		}
	}
	return CurrentApp{}, fmt.Errorf("failed to determine current app")
}

func parseAndroidCurrentApp(output string) (CurrentApp, bool) {
	for _, line := range strings.Split(output, "\n") {
		if !androidCurrentMarker(line) {
			continue
		}
		match := androidComponentPattern.FindStringSubmatch(line)
		if len(match) == 3 {
			return CurrentApp{AppID: match[1], Activity: match[2]}, true
		}
	}
	return CurrentApp{}, false
}

func androidCurrentMarker(line string) bool {
	for _, marker := range androidCurrentLines {
		if strings.Contains(line, marker) {
			return true
		}
	}
	return false
}
