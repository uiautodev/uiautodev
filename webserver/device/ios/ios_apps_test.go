package ios

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"

	goios "github.com/danielpaulus/go-ios/ios"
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
	original := iosDeviceForApps
	t.Cleanup(func() { iosDeviceForApps = original })
	iosDeviceForApps = func(string) (goios.DeviceEntry, error) {
		t.Fatal("device lookup should not run for an invalid scope")
		return goios.DeviceEntry{}, nil
	}

	d := &IOSDevice{udid: "test-udid"}
	_, err := d.ListApps(core.AppScope("invalid"))
	if err == nil || !strings.Contains(err.Error(), "invalid app scope") {
		t.Fatalf("ListApps error = %v, want invalid app scope", err)
	}
}

func TestValidateIOSAppScope(t *testing.T) {
	for _, scope := range []core.AppScope{core.AppScopeUser, core.AppScopeSystem, core.AppScopeAll} {
		if err := validateIOSAppScope(scope); err != nil {
			t.Fatalf("validateIOSAppScope(%q) = %v, want nil", scope, err)
		}
	}
	if err := validateIOSAppScope(core.AppScope("invalid")); err == nil || !strings.Contains(err.Error(), "invalid app scope") {
		t.Fatalf("validateIOSAppScope(invalid) = %v, want invalid app scope", err)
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

func saveIOSAppHooks(t *testing.T) {
	t.Helper()
	originalDevice := iosDeviceForApps
	originalZip := newIOSZipConduit
	originalProxy := newIOSInstallationProxy
	originalInstallTimeout := iosInstallTimeout
	originalUninstallTimeout := iosUninstallTimeout
	originalCloseWait := iosAppCloseWait
	t.Cleanup(func() {
		iosDeviceForApps = originalDevice
		newIOSZipConduit = originalZip
		newIOSInstallationProxy = originalProxy
		iosInstallTimeout = originalInstallTimeout
		iosUninstallTimeout = originalUninstallTimeout
		iosAppCloseWait = originalCloseWait
	})
}

type fakeIOSInstallConnection struct {
	closed       chan struct{}
	closeOnce    sync.Once
	sendStarted  chan struct{}
	sendReturned chan struct{}
}

func newFakeIOSInstallConnection() *fakeIOSInstallConnection {
	return &fakeIOSInstallConnection{
		closed:       make(chan struct{}),
		sendStarted:  make(chan struct{}),
		sendReturned: make(chan struct{}),
	}
}

func (f *fakeIOSInstallConnection) SendFile(string) error {
	close(f.sendStarted)
	defer close(f.sendReturned)
	<-f.closed
	return fmt.Errorf("connection closed")
}

func (f *fakeIOSInstallConnection) Close() error {
	f.closeOnce.Do(func() { close(f.closed) })
	return nil
}

type fakeIOSInstallationService struct {
	closed            chan struct{}
	closeOnce         sync.Once
	uninstallStarted  chan struct{}
	uninstallReturned chan struct{}
}

func newFakeIOSInstallationService() *fakeIOSInstallationService {
	return &fakeIOSInstallationService{
		closed:            make(chan struct{}),
		uninstallStarted:  make(chan struct{}),
		uninstallReturned: make(chan struct{}),
	}
}

func (f *fakeIOSInstallationService) Uninstall(string) error {
	close(f.uninstallStarted)
	defer close(f.uninstallReturned)
	<-f.closed
	return fmt.Errorf("connection closed")
}

func (f *fakeIOSInstallationService) Close() {
	f.closeOnce.Do(func() { close(f.closed) })
}

func channelClosed(ch <-chan struct{}) bool {
	select {
	case <-ch:
		return true
	default:
		return false
	}
}

func TestIOSInstallTimeoutClosesConnectionAndWaits(t *testing.T) {
	saveIOSAppHooks(t)
	iosDeviceForApps = func(string) (goios.DeviceEntry, error) { return goios.DeviceEntry{}, nil }
	iosInstallTimeout = 50 * time.Millisecond
	conn := newFakeIOSInstallConnection()
	newIOSZipConduit = func(goios.DeviceEntry) (iosInstallConnection, error) { return conn, nil }

	start := time.Now()
	err := installIOSPackage("udid", "/tmp/game.ipa")
	if err == nil || !strings.Contains(err.Error(), "timed out") {
		t.Fatalf("install error = %v, want timeout", err)
	}
	if elapsed := time.Since(start); elapsed > 2*time.Second {
		t.Fatalf("install timeout took %v", elapsed)
	}
	if !channelClosed(conn.closed) {
		t.Fatal("connection was not closed")
	}
	if !channelClosed(conn.sendStarted) {
		t.Fatal("SendFile was not started")
	}
	if !channelClosed(conn.sendReturned) {
		t.Fatal("timeout returned before the send worker exited")
	}
}

func TestIOSInstallTimeoutCoversServiceConnect(t *testing.T) {
	saveIOSAppHooks(t)
	iosDeviceForApps = func(string) (goios.DeviceEntry, error) { return goios.DeviceEntry{}, nil }
	iosInstallTimeout = 50 * time.Millisecond
	iosAppCloseWait = 50 * time.Millisecond
	block := make(chan struct{})
	newIOSZipConduit = func(goios.DeviceEntry) (iosInstallConnection, error) {
		<-block
		return nil, fmt.Errorf("blocked")
	}

	start := time.Now()
	err := installIOSPackage("udid", "/tmp/game.ipa")
	close(block)
	if err == nil || !strings.Contains(err.Error(), "timed out") {
		t.Fatalf("install error = %v, want timeout", err)
	}
	if elapsed := time.Since(start); elapsed > time.Second {
		t.Fatalf("install timeout covered connect but took %v", elapsed)
	}
}

func TestIOSUninstallTimeoutClosesConnectionAndWaits(t *testing.T) {
	saveIOSAppHooks(t)
	iosDeviceForApps = func(string) (goios.DeviceEntry, error) { return goios.DeviceEntry{}, nil }
	iosUninstallTimeout = 50 * time.Millisecond
	svc := newFakeIOSInstallationService()
	newIOSInstallationProxy = func(goios.DeviceEntry) (iosInstallationService, error) { return svc, nil }

	err := uninstallIOSApp("udid", "com.example.app")
	if err == nil || !strings.Contains(err.Error(), "timed out") {
		t.Fatalf("uninstall error = %v, want timeout", err)
	}
	if !channelClosed(svc.closed) {
		t.Fatal("service was not closed")
	}
	if !channelClosed(svc.uninstallStarted) {
		t.Fatal("Uninstall was not started")
	}
	if !channelClosed(svc.uninstallReturned) {
		t.Fatal("timeout returned before the uninstall worker exited")
	}
}
