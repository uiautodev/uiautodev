package ios

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"runtime"
	"testing"

	"github.com/danielpaulus/go-ios/ios/installationproxy"
	"github.com/uiautodev/uiautodev/webserver/device/internal/core"
)

func TestIOSAppBundleIDs(t *testing.T) {
	infos := []installationproxy.AppInfo{
		{installationproxy.CFBundleIdentifier: "com.example.two"},
		{installationproxy.CFBundleIdentifier: "com.example.one"},
		{installationproxy.CFBundleIdentifier: ""},
		{installationproxy.CFBundleIdentifier: "bad bundle"},
		{installationproxy.CFBundleIdentifier: "com.example.one"},
	}
	apps := iosAppBundleIDs(infos)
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

func TestIOSListAppsRejectsInvalidScope(t *testing.T) {
	d := &IOSDevice{udid: "test-udid"}
	if _, err := d.ListApps(core.AppScope("invalid")); err == nil {
		t.Fatal("expected an invalid app scope error")
	}
}

func TestWDALaunchAndTerminateApp(t *testing.T) {
	var launches []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			t.Errorf("unexpected method %s", r.Method)
		}
		var payload map[string]string
		if err := json.NewDecoder(r.Body).Decode(&payload); err != nil {
			t.Errorf("decode payload: %v", err)
		}
		switch r.URL.Path {
		case "/wda/apps/launch":
			launches = append(launches, "launch:"+payload["bundleId"])
		case "/wda/apps/terminate":
			launches = append(launches, "terminate:"+payload["bundleId"])
		default:
			t.Errorf("unexpected path %s", r.URL.Path)
		}
		_, _ = w.Write([]byte(`{"value":null}`))
	}))
	defer srv.Close()

	client := NewWDAClient(srv.URL)
	if err := client.LaunchApp("com.example.app"); err != nil {
		t.Fatalf("launch: %v", err)
	}
	if err := client.TerminateApp("com.example.app"); err != nil {
		t.Fatalf("terminate: %v", err)
	}
	if len(launches) != 2 || launches[0] != "launch:com.example.app" || launches[1] != "terminate:com.example.app" {
		t.Fatalf("unexpected calls: %v", launches)
	}
}

func TestWDALaunchAppFallsBackToSession(t *testing.T) {
	var sessionLaunched bool
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/wda/apps/launch":
			w.WriteHeader(http.StatusNotFound)
		case "/status":
			_, _ = w.Write([]byte(`{"value":{"sessionId":"abc"},"sessionId":"abc"}`))
		case "/session/abc/wda/apps/launch":
			sessionLaunched = true
			_, _ = w.Write([]byte(`{"value":null}`))
		default:
			t.Errorf("unexpected path %s", r.URL.Path)
		}
	}))
	defer srv.Close()

	client := NewWDAClient(srv.URL)
	if err := client.LaunchApp("com.example.app"); err != nil {
		t.Fatalf("launch: %v", err)
	}
	if !sessionLaunched {
		t.Fatal("expected session fallback")
	}
}

func TestWDAActiveAppInfo(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/wda/activeAppInfo" {
			t.Errorf("unexpected path %s", r.URL.Path)
		}
		_, _ = w.Write([]byte(`{"value":{"bundleId":"com.example.app","name":"Example"}}`))
	}))
	defer srv.Close()

	client := NewWDAClient(srv.URL)
	info, err := client.ActiveAppInfo()
	if err != nil {
		t.Fatalf("active app info: %v", err)
	}
	if info.BundleID != "com.example.app" || info.Name != "Example" {
		t.Fatalf("got %+v", info)
	}
}

func TestWDAActiveAppInfoFallsBackToSession(t *testing.T) {
	var sessionUsed bool
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/wda/activeAppInfo":
			w.WriteHeader(http.StatusNotFound)
		case "/status":
			_, _ = w.Write([]byte(`{"value":{"sessionId":"abc"},"sessionId":"abc"}`))
		case "/session/abc/wda/activeAppInfo":
			sessionUsed = true
			_, _ = w.Write([]byte(`{"value":{"bundleId":"com.example.app"}}`))
		default:
			t.Errorf("unexpected path %s", r.URL.Path)
		}
	}))
	defer srv.Close()

	client := NewWDAClient(srv.URL)
	info, err := client.ActiveAppInfo()
	if err != nil {
		t.Fatalf("active app info: %v", err)
	}
	if !sessionUsed || info.BundleID != "com.example.app" {
		t.Fatalf("sessionUsed=%v info=%+v", sessionUsed, info)
	}
}

func TestIOSInstallApp(t *testing.T) {
	original := installIOSPackage
	t.Cleanup(func() { installIOSPackage = original })

	var gotUDID, gotPath string
	installIOSPackage = func(udid, ipaPath string) error {
		gotUDID = udid
		gotPath = ipaPath
		return nil
	}

	d := &IOSDevice{udid: "test-udid"}
	if err := d.InstallApp("/tmp/game.ipa"); err != nil {
		t.Fatalf("install: %v", err)
	}
	if gotUDID != "test-udid" || gotPath != "/tmp/game.ipa" {
		t.Fatalf("installer got udid=%q path=%q", gotUDID, gotPath)
	}
	if ext := d.PackageExtension(); ext != core.IOSPackageExtension {
		t.Fatalf("package extension %q", ext)
	}
}

func TestIOSInstallAppRejectsOtherPackages(t *testing.T) {
	d := &IOSDevice{udid: "test-udid"}
	if err := d.InstallApp("/tmp/game.hap"); err == nil {
		t.Fatal("expected an extension error")
	}
}

func TestIOSUninstallApp(t *testing.T) {
	original := uninstallIOSApp
	t.Cleanup(func() { uninstallIOSApp = original })

	var gotUDID, gotBundleID string
	uninstallIOSApp = func(udid, bundleID string) error {
		gotUDID = udid
		gotBundleID = bundleID
		return nil
	}

	d := &IOSDevice{udid: "test-udid"}
	if err := d.UninstallApp("com.example.app"); err != nil {
		t.Fatalf("uninstall: %v", err)
	}
	if gotUDID != "test-udid" || gotBundleID != "com.example.app" {
		t.Fatalf("uninstaller got udid=%q bundle=%q", gotUDID, gotBundleID)
	}
}

func TestIOSUninstallAppRejectsInvalidBundleID(t *testing.T) {
	d := &IOSDevice{udid: "test-udid"}
	if err := d.UninstallApp("bad bundle"); err == nil {
		t.Fatal("expected an invalid app_id error")
	}
}

func TestIOSUninstallAppSimulator(t *testing.T) {
	if runtime.GOOS != "darwin" {
		t.Skip("simctl uninstall is macOS only")
	}
	logPath := installFakeXcrun(t)

	const udid = "AAAAAAAA-1111-2222-3333-444444444444"
	d := &IOSDevice{udid: udid, simulator: true}
	if err := d.UninstallApp("com.example.app"); err != nil {
		t.Fatalf("uninstall: %v", err)
	}
	data, err := os.ReadFile(logPath)
	if err != nil {
		t.Fatalf("read xcrun log: %v", err)
	}
	want := "simctl\nuninstall\n" + udid + "\ncom.example.app\n"
	if string(data) != want {
		t.Fatalf("xcrun args = %q, want %q", string(data), want)
	}
}
