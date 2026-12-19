package android

import (
	"strings"
	"testing"
	"time"

	"github.com/codeskyblue/go-adbkit/adb"
	"github.com/uiautodev/uiautodev/webserver/device/internal/core"
)

func TestParseAndroidPackageList(t *testing.T) {
	output := strings.Join([]string{
		"package:com.example.one",
		"package:com.example.two",
		"",
		"package:com.example.one",
		"WARNING: linker: unused",
		"package:com.example..bad",
	}, "\n")
	apps := core.ParseAndroidPackageList(output)
	want := []string{"com.example.one", "com.example.two"}
	if len(apps) != len(want) {
		t.Fatalf("got %v, want %v", apps, want)
	}
	for i := range want {
		if apps[i] != want[i] {
			t.Fatalf("got %v, want %v", apps, want)
		}
	}
}

func TestParseAndroidResolvedActivity(t *testing.T) {
	output := "priority=0 preferredOrder=0 match=0x108000 specificIndex=-1\ncom.example.app/.MainActivity\n"
	if got := core.ParseAndroidResolvedActivity(output, "com.example.app"); got != ".MainActivity" {
		t.Fatalf("got %q, want .MainActivity", got)
	}
	if got := core.ParseAndroidResolvedActivity("com.other.app/.Main", "com.example.app"); got != "" {
		t.Fatalf("got %q, want empty for mismatched package", got)
	}
	if got := core.ParseAndroidResolvedActivity("No activity found", "com.example.app"); got != "" {
		t.Fatalf("got %q, want empty", got)
	}
}

func TestAndroidComponent(t *testing.T) {
	component, activity, err := core.AndroidComponent("com.example.app", "com.example.app.Main")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if component != "com.example.app/com.example.app.Main" || activity != "com.example.app.Main" {
		t.Fatalf("got %q %q", component, activity)
	}

	component, _, err = core.AndroidComponent("com.example.app", "com.example.app.Main")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if component != "com.example.app/com.example.app.Main" {
		t.Fatalf("got %q", component)
	}

	component, activity, err = core.AndroidComponent("com.example.app", "com.example.app/.Main")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if component != "com.example.app/.Main" || activity != ".Main" {
		t.Fatalf("got %q %q", component, activity)
	}

	if _, _, err := core.AndroidComponent("com.example.app", "bad;rm -rf"); err == nil {
		t.Fatal("expected invalid activity error")
	}
}

func TestAndroidLaunchFailure(t *testing.T) {
	cases := []struct {
		name   string
		output string
		failed bool
	}{
		{
			name:   "success",
			output: "Starting: Intent { cmp=com.ugreen.pro/.ui.Splash }\n",
		},
		{
			name:   "already running",
			output: "Warning: Activity not started, its current task has been brought to the front",
		},
		{
			name: "missing activity",
			output: "Starting: Intent { cmp=com.ugreen.pro/.MissingActivity }\n" +
				"Error type 3\n" +
				"Error: Activity class {com.ugreen.pro/com.ugreen.pro.MissingActivity} does not exist.\n",
			failed: true,
		},
		{
			name: "security exception",
			output: "Starting: Intent { cmp=com.example.app/.Secret }\n" +
				"Exception occurred while executing 'start':\n" +
				"java.lang.SecurityException: Permission Denial",
			failed: true,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			failure := core.AndroidLaunchFailure(tc.output)
			if tc.failed && failure == "" {
				t.Fatalf("expected failure for %q", tc.output)
			}
			if !tc.failed && failure != "" {
				t.Fatalf("unexpected failure %q", failure)
			}
		})
	}
}

func TestParseAndroidCurrentApp(t *testing.T) {
	output := strings.Join([]string{
		"  mCurrentFocus=Window{1 u0 com.example.app/com.example.app.MainActivity}",
		"  mFocusedApp=ActivityRecord{1 u0 com.example.app/.MainActivity t1}",
	}, "\n")
	app, ok := core.ParseAndroidCurrentApp(output)
	if !ok {
		t.Fatal("expected current app")
	}
	if app.AppID != "com.example.app" || app.Activity != "com.example.app.MainActivity" {
		t.Fatalf("got %+v", app)
	}

	if _, ok := core.ParseAndroidCurrentApp("mCurrentFocus=null"); ok {
		t.Fatal("expected no current app")
	}
	if _, ok := core.ParseAndroidCurrentApp("unrelated output"); ok {
		t.Fatal("expected no current app")
	}
}

func TestParseAndroidUninstallOutput(t *testing.T) {
	if err := core.ParseAndroidUninstallOutput("Success\n", "com.example.app"); err != nil {
		t.Fatalf("expected success, got %v", err)
	}
	for _, output := range []string{
		"Failure [DELETE_FAILED_INTERNAL_ERROR]",
		"Failure [DELETE_FAILED_USER_RESTRICTED]",
		"",
	} {
		if err := core.ParseAndroidUninstallOutput(output, "com.example.app"); err == nil {
			t.Fatalf("expected error for %q", output)
		}
	}
}

func TestAndroidUninstallApp(t *testing.T) {
	original := uninstallAndroidApp
	t.Cleanup(func() { uninstallAndroidApp = original })

	var got string
	uninstallAndroidApp = func(_ *AndroidDevice, appID string) (string, error) {
		got = appID
		return "Success\n", nil
	}

	d := &AndroidDevice{serial: "test"}
	if err := d.UninstallApp("com.example.app"); err != nil {
		t.Fatalf("uninstall: %v", err)
	}
	if got != "com.example.app" {
		t.Fatalf("uninstaller got %q", got)
	}
}

func TestAndroidUninstallAppRejectsInvalidID(t *testing.T) {
	d := &AndroidDevice{serial: "test"}
	if err := d.UninstallApp("bad; rm -rf /"); err == nil {
		t.Fatal("expected invalid app_id error")
	}
}

func TestAndroidUninstallAppReportsFailure(t *testing.T) {
	original := uninstallAndroidApp
	t.Cleanup(func() { uninstallAndroidApp = original })
	uninstallAndroidApp = func(*AndroidDevice, string) (string, error) {
		return "Failure [DELETE_FAILED_INTERNAL_ERROR]", nil
	}

	d := &AndroidDevice{serial: "test"}
	err := d.UninstallApp("com.example.app")
	if err == nil || !strings.Contains(err.Error(), "DELETE_FAILED_INTERNAL_ERROR") {
		t.Fatalf("expected failure output error, got %v", err)
	}
}

func TestAndroidInstallApp(t *testing.T) {
	original := installAndroidPackage
	t.Cleanup(func() { installAndroidPackage = original })

	var got string
	installAndroidPackage = func(_ *adb.Device, apkPath string, _ adb.InstallProgressFunc) (bool, error) {
		got = apkPath
		return true, nil
	}

	d := &AndroidDevice{serial: "test"}
	if err := d.InstallApp("/tmp/game.apk"); err != nil {
		t.Fatalf("install: %v", err)
	}
	if got != "/tmp/game.apk" {
		t.Fatalf("installer got %q", got)
	}
	if ext := d.PackageExtension(); ext != core.AndroidPackageExtension {
		t.Fatalf("package extension %q", ext)
	}
}

func TestAndroidInstallAppWithProgress(t *testing.T) {
	original := installAndroidPackage
	t.Cleanup(func() { installAndroidPackage = original })

	installAndroidPackage = func(_ *adb.Device, _ string, onProgress adb.InstallProgressFunc) (bool, error) {
		if onProgress != nil {
			onProgress(adb.InstallProgress{Sent: 2, Total: 8})
			onProgress(adb.InstallProgress{Sent: 8, Total: 8})
		}
		return true, nil
	}

	d := &AndroidDevice{serial: "test"}
	var updates [][2]int64
	if err := d.InstallAppWithProgress("/tmp/game.apk", func(sent, total int64) {
		updates = append(updates, [2]int64{sent, total})
	}); err != nil {
		t.Fatalf("install: %v", err)
	}
	want := [][2]int64{{2, 8}, {8, 8}}
	if len(updates) != len(want) {
		t.Fatalf("progress updates = %v, want %v", updates, want)
	}
	for i := range want {
		if updates[i] != want[i] {
			t.Fatalf("progress updates = %v, want %v", updates, want)
		}
	}
}

func TestAndroidInstallAppRejectsOtherPackages(t *testing.T) {
	d := &AndroidDevice{serial: "test"}
	if err := d.InstallApp("/tmp/game.hap"); err == nil {
		t.Fatal("expected an extension error")
	}
}

func TestAndroidInstallAppReportsRejectedPackage(t *testing.T) {
	original := installAndroidPackage
	t.Cleanup(func() { installAndroidPackage = original })
	installAndroidPackage = func(_ *adb.Device, _ string, _ adb.InstallProgressFunc) (bool, error) {
		return false, nil
	}

	d := &AndroidDevice{serial: "test"}
	if err := d.InstallApp("/tmp/game.apk"); err == nil {
		t.Fatal("expected an install failure")
	}
}

func TestAndroidInstallAppTimesOut(t *testing.T) {
	originalInstall := installAndroidPackage
	originalTimeout := androidInstallTimeout
	t.Cleanup(func() {
		installAndroidPackage = originalInstall
		androidInstallTimeout = originalTimeout
	})

	release := make(chan struct{})
	defer close(release)
	installAndroidPackage = func(_ *adb.Device, _ string, _ adb.InstallProgressFunc) (bool, error) {
		<-release
		return true, nil
	}
	androidInstallTimeout = 20 * time.Millisecond

	d := &AndroidDevice{serial: "test"}
	start := time.Now()
	err := d.InstallApp("/tmp/game.apk")
	if err == nil || !strings.Contains(err.Error(), "timed out") {
		t.Fatalf("expected a timeout error, got %v", err)
	}
	if elapsed := time.Since(start); elapsed > 2*time.Second {
		t.Fatalf("install did not return promptly: %s", elapsed)
	}
}
