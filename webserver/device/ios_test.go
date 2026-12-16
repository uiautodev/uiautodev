package device

import (
	"os"
	"testing"
	"time"
)

// simulatorIntegrationEnv gates tests that install and launch the devicekit
// runner on a real booted simulator. Without it, go test ./... would download a
// runner from the internet and terminate the one a running daemon is using.
const simulatorIntegrationEnv = "UIAUTODEV_TEST_SIMULATOR"

func simulatorIntegrationEnabled() bool {
	return os.Getenv(simulatorIntegrationEnv) != ""
}

func TestIOSDeviceUsesConfiguredConfig(t *testing.T) {
	SetIOSConfigResolver(func(udid string) IOSConfig {
		if udid == "custom" {
			return IOSConfig{WDA: 8200, MJPEG: 9200, BundleID: "com.example.WDA.xctrunner"}
		}
		return IOSConfig{}
	})
	t.Cleanup(func() { SetIOSConfigResolver(nil) })

	custom := NewIOSDevice("custom")
	if custom.wdaPort != 8200 || custom.mjpegPort != 9200 {
		t.Errorf("configured ports not applied: wda=%d mjpeg=%d", custom.wdaPort, custom.mjpegPort)
	}
	if custom.wdaBundle != "com.example.WDA.xctrunner" {
		t.Errorf("configured bundle id not applied: %q", custom.wdaBundle)
	}
	if got := custom.wdaURL(); got != "http://localhost:8200" {
		t.Errorf("wdaURL() = %q, want http://localhost:8200", got)
	}

	fallback := NewIOSDevice("other")
	if fallback.wdaPort != DefaultWDAPort || fallback.mjpegPort != DefaultWDAMJPEGPort {
		t.Errorf("default ports not applied: wda=%d mjpeg=%d", fallback.wdaPort, fallback.mjpegPort)
	}
	if fallback.wdaBundle != DefaultWDABundleID {
		t.Errorf("default bundle id not applied: %q", fallback.wdaBundle)
	}
}

func resetIOSVersionCacheForTest() {
	iosOSVersionCacheMu.Lock()
	iosOSVersionCache = map[string]iosOSVersionCacheEntry{}
	iosOSVersionInflight = map[string]*iosOSVersionCall{}
	iosOSVersionCacheMu.Unlock()
}

func TestIOSInfoIsOnline(t *testing.T) {
	orig := iosProductVersionLookup
	iosProductVersionLookup = func(string) string { return "" }
	resetIOSVersionCacheForTest()
	t.Cleanup(func() {
		iosProductVersionLookup = orig
		resetIOSVersionCacheForTest()
	})
	device := NewIOSDevice("udid-test")
	info := device.Info()
	if info.Disabled {
		t.Error("iOS devices listed by the local API should not be disabled")
	}
	if info.ID != "i-udid-test" {
		t.Errorf("Info().ID = %q, want i-udid-test", info.ID)
	}
	if info.Platform != "ios" {
		t.Errorf("Info().Platform = %q, want ios", info.Platform)
	}
}

func TestIOSInfoPhysicalOSVersion(t *testing.T) {
	orig := iosProductVersionLookup
	calls := 0
	iosProductVersionLookup = func(udid string) string {
		if udid != "udid-version" {
			t.Errorf("lookup udid = %q", udid)
		}
		calls++
		return "17.4"
	}
	resetIOSVersionCacheForTest()
	t.Cleanup(func() {
		iosProductVersionLookup = orig
		resetIOSVersionCacheForTest()
	})

	for i := 0; i < 2; i++ {
		info := NewIOSDevice("udid-version").Info()
		if got := info.Props["os_version"]; got != "17.4" {
			t.Errorf("Info().Props[os_version] = %v, want 17.4", got)
		}
	}
	if calls != 1 {
		t.Errorf("version lookup called %d times, want 1 cached lookup", calls)
	}
}

func TestIOSInfoPhysicalVersionTimeout(t *testing.T) {
	origLookup := iosProductVersionLookup
	origTimeout := iosProductVersionTimeout
	unblock := make(chan struct{})
	iosProductVersionLookup = func(string) string {
		<-unblock
		return "17.4"
	}
	iosProductVersionTimeout = 20 * time.Millisecond
	resetIOSVersionCacheForTest()
	t.Cleanup(func() {
		close(unblock)
		iosProductVersionLookup = origLookup
		iosProductVersionTimeout = origTimeout
		resetIOSVersionCacheForTest()
	})

	start := time.Now()
	info := NewIOSDevice("udid-slow").Info()
	if elapsed := time.Since(start); elapsed > time.Second {
		t.Errorf("Info() took %v, want timeout near 20ms", elapsed)
	}
	if _, ok := info.Props["os_version"]; ok {
		t.Errorf("timed out lookup set os_version = %v", info.Props["os_version"])
	}
}

func TestIOSEnsureWDALockSharedPerSerial(t *testing.T) {
	a := NewIOSDevice("udid-1")
	b := NewIOSDevice("udid-1")
	c := NewIOSDevice("udid-2")

	if a.ensureWDALock() != b.ensureWDALock() {
		t.Error("instances of the same serial should share one lock")
	}
	if a.ensureWDALock() == c.ensureWDALock() {
		t.Error("different serials should use different locks")
	}
}

// getTestIOSDevice returns the first available iOS device, or skips the test if none available
func getTestIOSDevice(t *testing.T) *IOSDevice {
	t.Helper()

	manager := &IOSDeviceManager{}
	serials, err := manager.ListSerials()
	if err != nil {
		t.Skipf("No iOS devices available (or failed to list devices): %v", err)
		return nil
	}

	if len(serials) == 0 {
		t.Skip("No iOS devices connected")
		return nil
	}

	// Prefer a physical device: a simulator needs the devicekit runner and its
	// first-use download, which would slow down the general test suite.
	udid := serials[0]
	physical := ""
	for _, serial := range serials {
		if !isSimulatorUDID(serial) {
			physical = serial
			break
		}
	}
	if physical != "" {
		udid = physical
	} else if !simulatorIntegrationEnabled() {
		t.Skipf("only iOS simulators are available; set %s=1 to run simulator tests", simulatorIntegrationEnv)
	}
	t.Logf("Using device: %s", udid)
	return NewIOSDevice(udid)
}

func TestListIosDeviceSerials(t *testing.T) {
	serials, err := (&IOSDeviceManager{}).ListSerials()
	if err != nil {
		t.Skipf("Skipping TestListIosDeviceSerials: failed to list iOS devices: %v", err)
		return
	}
	t.Logf("iOS device serials: %v", serials)

	// Basic sanity check: we should get a list (even if it's empty)
	if serials == nil {
		t.Errorf("ListIosDeviceSerials returned nil slice")
	}
}

func TestIOSScreenshot(t *testing.T) {
	device := getTestIOSDevice(t)
	if device == nil {
		return
	}
	if device.simulator {
		if err := device.EnsureWDA(); err != nil {
			t.Skipf("devicekit runner unavailable: %v", err)
		}
	}

	img, err := device.Screenshot()
	if err != nil {
		t.Errorf("Screenshot failed: %v", err)
		return
	}

	if img == nil {
		t.Error("Screenshot returned nil image")
		return
	}

	bounds := img.Bounds()
	t.Logf("Screenshot successful: size=%dx%d", bounds.Dx(), bounds.Dy())

	if bounds.Dx() == 0 || bounds.Dy() == 0 {
		t.Error("Screenshot has invalid dimensions")
	}
}
