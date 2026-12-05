package device

import (
	"bytes"
	"fmt"
	"io"
	"net"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/codeskyblue/go-adbkit/adb"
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
	apps := parseAndroidPackageList(output)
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
	if got := parseAndroidResolvedActivity(output, "com.example.app"); got != ".MainActivity" {
		t.Fatalf("got %q, want .MainActivity", got)
	}
	if got := parseAndroidResolvedActivity("com.other.app/.Main", "com.example.app"); got != "" {
		t.Fatalf("got %q, want empty for mismatched package", got)
	}
	if got := parseAndroidResolvedActivity("No activity found", "com.example.app"); got != "" {
		t.Fatalf("got %q, want empty", got)
	}
}

func TestAndroidComponent(t *testing.T) {
	component, activity, err := androidComponent("com.example.app", "com.example.app.Main")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if component != "com.example.app/com.example.app.Main" || activity != "com.example.app.Main" {
		t.Fatalf("got %q %q", component, activity)
	}

	component, _, err = androidComponent("com.example.app", "com.example.app.Main")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if component != "com.example.app/com.example.app.Main" {
		t.Fatalf("got %q", component)
	}

	component, activity, err = androidComponent("com.example.app", "com.example.app/.Main")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if component != "com.example.app/.Main" || activity != ".Main" {
		t.Fatalf("got %q %q", component, activity)
	}

	if _, _, err := androidComponent("com.example.app", "bad;rm -rf"); err == nil {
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
			failure := androidLaunchFailure(tc.output)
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
	app, ok := parseAndroidCurrentApp(output)
	if !ok {
		t.Fatal("expected current app")
	}
	if app.AppID != "com.example.app" || app.Activity != "com.example.app.MainActivity" {
		t.Fatalf("got %+v", app)
	}

	if _, ok := parseAndroidCurrentApp("mCurrentFocus=null"); ok {
		t.Fatal("expected no current app")
	}
	if _, ok := parseAndroidCurrentApp("unrelated output"); ok {
		t.Fatal("expected no current app")
	}
}

func TestAndroidInstallApp(t *testing.T) {
	original := installAndroidPackage
	t.Cleanup(func() { installAndroidPackage = original })

	var got string
	installAndroidPackage = func(_ *adb.Device, apkPath string) (bool, error) {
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
	if ext := d.PackageExtension(); ext != AndroidPackageExtension {
		t.Fatalf("package extension %q", ext)
	}
}

// deadlineConn records the deadline installed by the streaming installer.
type deadlineConn struct {
	net.Conn
	deadline time.Time
}

func (c *deadlineConn) SetDeadline(deadline time.Time) error {
	c.deadline = deadline
	return c.Conn.SetDeadline(deadline)
}

func TestAndroidInstallPackageStreamsNulSeparatedAbbExec(t *testing.T) {
	originalTransport := newAndroidInstallTransport
	originalSupports := androidSupportsAbbExec
	originalFallback := installAndroidPackageFallback
	t.Cleanup(func() {
		newAndroidInstallTransport = originalTransport
		androidSupportsAbbExec = originalSupports
		installAndroidPackageFallback = originalFallback
	})

	androidSupportsAbbExec = func(*adb.Device) (bool, error) { return true, nil }
	fallbackCalled := false
	installAndroidPackageFallback = func(*adb.Device, string) (bool, error) {
		fallbackCalled = true
		return false, nil
	}

	packageBytes := []byte("apk-bytes")
	apkPath := filepath.Join(t.TempDir(), "game.apk")
	if err := os.WriteFile(apkPath, packageBytes, 0o644); err != nil {
		t.Fatalf("write package: %v", err)
	}

	clientConn, serverConn := net.Pipe()
	recording := &deadlineConn{Conn: clientConn}
	newAndroidInstallTransport = func(*adb.Device) (*adb.Transport, error) {
		return adb.NewTransport(recording), nil
	}

	serverErr := make(chan error, 1)
	go func() {
		defer serverConn.Close()
		header := make([]byte, 4)
		if _, err := io.ReadFull(serverConn, header); err != nil {
			serverErr <- err
			return
		}
		length, err := strconv.ParseInt(string(header), 16, 64)
		if err != nil {
			serverErr <- fmt.Errorf("parse command length %q: %w", header, err)
			return
		}
		command := make([]byte, length)
		if _, err := io.ReadFull(serverConn, command); err != nil {
			serverErr <- err
			return
		}
		want := "abb_exec:package\x00install\x00-S\x00" + strconv.Itoa(len(packageBytes))
		if string(command) != want {
			serverErr <- fmt.Errorf("command %q, want %q", command, want)
			return
		}
		if _, err := serverConn.Write([]byte(adb.StatusOkay)); err != nil {
			serverErr <- err
			return
		}
		body := make([]byte, len(packageBytes))
		if _, err := io.ReadFull(serverConn, body); err != nil {
			serverErr <- err
			return
		}
		if !bytes.Equal(body, packageBytes) {
			serverErr <- fmt.Errorf("streamed %q, want %q", body, packageBytes)
			return
		}
		if _, err := serverConn.Write([]byte("Success\n")); err != nil {
			serverErr <- err
			return
		}
		serverErr <- nil
	}()

	installed, err := installAndroidPackage(&adb.Device{}, apkPath)
	if err != nil {
		t.Fatalf("install: %v", err)
	}
	if !installed {
		t.Fatal("expected the install to succeed")
	}
	if fallbackCalled {
		t.Fatal("used the fallback installer despite abb_exec support")
	}
	if recording.deadline.IsZero() {
		t.Fatal("install transport has no deadline")
	}
	if err := <-serverErr; err != nil {
		t.Fatal(err)
	}
}

func TestAndroidInstallPackageFallsBackWithoutAbbExec(t *testing.T) {
	originalTransport := newAndroidInstallTransport
	originalSupports := androidSupportsAbbExec
	originalFallback := installAndroidPackageFallback
	t.Cleanup(func() {
		newAndroidInstallTransport = originalTransport
		androidSupportsAbbExec = originalSupports
		installAndroidPackageFallback = originalFallback
	})

	tests := []struct {
		name      string
		supported bool
		probeErr  error
	}{
		{name: "no abb_exec", supported: false},
		{name: "probe error", probeErr: fmt.Errorf("features unavailable")},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			androidSupportsAbbExec = func(*adb.Device) (bool, error) {
				return tt.supported, tt.probeErr
			}
			transportCalled := false
			newAndroidInstallTransport = func(*adb.Device) (*adb.Transport, error) {
				transportCalled = true
				return nil, fmt.Errorf("unexpected streaming install")
			}
			var gotPath string
			installAndroidPackageFallback = func(_ *adb.Device, apkPath string) (bool, error) {
				gotPath = apkPath
				return true, nil
			}

			installed, err := installAndroidPackage(&adb.Device{}, "/tmp/game.apk")
			if err != nil {
				t.Fatalf("install: %v", err)
			}
			if !installed {
				t.Fatal("expected the fallback install to succeed")
			}
			if transportCalled {
				t.Fatal("used the streaming transport without abb_exec")
			}
			if gotPath != "/tmp/game.apk" {
				t.Fatalf("fallback got %q", gotPath)
			}
		})
	}
}

func TestAndroidInstallPackageStreamedReportsDeviceFailure(t *testing.T) {
	original := newAndroidInstallTransport
	t.Cleanup(func() { newAndroidInstallTransport = original })

	apkPath := filepath.Join(t.TempDir(), "game.apk")
	if err := os.WriteFile(apkPath, []byte("apk-bytes"), 0o644); err != nil {
		t.Fatalf("write package: %v", err)
	}

	clientConn, serverConn := net.Pipe()
	newAndroidInstallTransport = func(*adb.Device) (*adb.Transport, error) {
		return adb.NewTransport(clientConn), nil
	}

	serverErr := make(chan error, 1)
	go func() {
		defer serverConn.Close()
		header := make([]byte, 4)
		if _, err := io.ReadFull(serverConn, header); err != nil {
			serverErr <- err
			return
		}
		length, err := strconv.ParseInt(string(header), 16, 64)
		if err != nil {
			serverErr <- fmt.Errorf("parse command length %q: %w", header, err)
			return
		}
		if _, err := io.CopyN(io.Discard, serverConn, length); err != nil {
			serverErr <- err
			return
		}
		if _, err := serverConn.Write([]byte(adb.StatusOkay)); err != nil {
			serverErr <- err
			return
		}
		if _, err := io.CopyN(io.Discard, serverConn, int64(len("apk-bytes"))); err != nil {
			serverErr <- err
			return
		}
		if _, err := serverConn.Write([]byte("Failure [INSTALL_FAILED_INVALID_APK]\n")); err != nil {
			serverErr <- err
			return
		}
		serverErr <- nil
	}()

	installed, err := installAndroidPackageStreamed(&adb.Device{}, apkPath)
	if err == nil {
		t.Fatal("expected the install to report a failure")
	}
	if installed {
		t.Fatal("expected the install result to be false")
	}
	if !strings.Contains(err.Error(), "INSTALL_FAILED_INVALID_APK") {
		t.Fatalf("error %q lost the device reason", err)
	}
	if err := <-serverErr; err != nil {
		t.Fatal(err)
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
	installAndroidPackage = func(_ *adb.Device, _ string) (bool, error) {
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
	installAndroidPackage = func(_ *adb.Device, _ string) (bool, error) {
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
