package iosnative

import (
	"context"
	"errors"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/danielpaulus/go-ios/ios"
	"github.com/danielpaulus/go-ios/ios/imagemounter"
)

// resetDDIHooks restores the DDI hook variables and the failure memory
// after a test.
func resetDDIHooks(t *testing.T) {
	t.Helper()
	origTunnel, origDevice, origDir, origMounter, origEnsure := ddiEnsureTunnel, ddiGetDevice, ddiRestoreDir, ddiNewCryptexMounter, nativeEnsureDDI
	t.Cleanup(func() {
		ddiEnsureTunnel, ddiGetDevice, ddiRestoreDir, ddiNewCryptexMounter, nativeEnsureDDI = origTunnel, origDevice, origDir, origMounter, origEnsure
		ddiMu.Lock()
		ddiAttempts = map[string]time.Time{}
		ddiInstalls = map[string]*ddiInstallCall{}
		ddiMu.Unlock()
		nativeClientsMu.Lock()
		nativeClients = map[string]*iosNativeClient{}
		nativeClientsMu.Unlock()
	})
}

// rsdWithPorts builds an RSD provider exposing exactly the named services.
func rsdWithPorts(ports map[string]int) ios.RsdPortProvider {
	return fakeRSDPorts(ports)
}

// deviceWithServices returns a device entry advertising the given services
// plus cryptexd.
func deviceWithServices(t *testing.T, services map[string]int) ios.DeviceEntry {
	t.Helper()
	ports := map[string]int{ddiCryptexService: 60001}
	for name, port := range services {
		ports[name] = port
	}
	return ios.DeviceEntry{Properties: ios.DeviceProperties{SerialNumber: "udid"}, Rsd: rsdWithPorts(ports)}
}

func TestMissingNativeServicesListsGaps(t *testing.T) {
	complete := deviceWithServices(t, map[string]int{
		nativeAXServiceName: 1, nativeAppServiceName: 2, nativeDisplayServiceName: 3,
		nativePasteboardService: 4, nativeUniversalHIDName: 5, nativeIndigoHIDName: 6,
	})
	if missing := MissingNativeServices(complete); len(missing) != 0 {
		t.Fatalf("complete services reported missing: %v", missing)
	}

	withoutDDI := deviceWithServices(t, map[string]int{
		nativeAXServiceName:    1,
		nativeUniversalHIDName: 5,
		nativeIndigoHIDName:    6,
	})
	missing := MissingNativeServices(withoutDDI)
	if len(missing) != 3 {
		t.Fatalf("missing = %v, want appservice, displayservice and pasteboard", missing)
	}
	joined := strings.Join(missing, ",")
	if !strings.Contains(joined, nativeAppServiceName) || !strings.Contains(joined, nativeDisplayServiceName) {
		t.Fatalf("missing does not name the coredevice services: %v", missing)
	}

	if missing := MissingNativeServices(ios.DeviceEntry{}); len(missing) != len(nativeRequiredServices()) {
		t.Fatalf("device without RSD reported %v", missing)
	}
}

func TestEnsureDDISkipsWhenCryptexdMissing(t *testing.T) {
	resetDDIHooks(t)
	origTunnel, origDevice := ddiEnsureTunnel, ddiGetDevice
	ddiEnsureTunnel = func(string) error { return nil }
	// No cryptexd port: the device cannot receive the install at all.
	ddiGetDevice = func(string) (ios.DeviceEntry, error) {
		return ios.DeviceEntry{Rsd: rsdWithPorts(map[string]int{nativeAXServiceName: 1})}, nil
	}
	t.Cleanup(func() {
		ddiEnsureTunnel, ddiGetDevice = origTunnel, origDevice
	})

	err := EnsureDDI("udid")
	if !errors.Is(err, ErrDDIIneligible) {
		t.Fatalf("EnsureDDI without cryptexd = %v, want ErrDDIIneligible", err)
	}
	if !strings.Contains(err.Error(), ddiCryptexService) {
		t.Fatalf("error does not name %s: %v", ddiCryptexService, err)
	}
	// Ineligible devices must not poison the retry window: a fix on the
	// device (Developer Mode on, tunnel up) takes effect immediately.
	if ddiRecentlyFailed("udid") {
		t.Fatalf("ineligible device was put into the retry backoff")
	}
}

func TestEnsureDDIInstallsOnceAndVerifies(t *testing.T) {
	resetDDIHooks(t)

	ddiEnsureTunnel = func(string) error { return nil }
	// The device is missing the DDI-provided services, so EnsureDDI runs.
	device := deviceWithServices(t, map[string]int{
		nativeAXServiceName: 1,
	})
	ddiGetDevice = func(string) (ios.DeviceEntry, error) { return device, nil }
	ddiRestoreDir = func(_ context.Context) (string, error) { return "/restore", nil }

	installs := 0
	lists := 0
	ddiNewCryptexMounter = func(ios.DeviceEntry) (ddiCryptexMounter, error) {
		return &fakeCryptexMounter{
			cryptexes: func() []imagemounter.RemoteCryptex {
				lists++
				// Before the first install the DDI is absent; after it the
				// device reports it as installed.
				if installs == 0 {
					return nil
				}
				return []imagemounter.RemoteCryptex{{Identifier: "com.apple.MobileAsset.DDI", Version: "27.5.x"}}
			},
			mount: func(string) error {
				installs++
				return nil
			},
		}, nil
	}

	if err := EnsureDDI("udid"); err != nil {
		t.Fatalf("EnsureDDI: %v", err)
	}
	if installs != 1 || lists < 1 {
		t.Fatalf("installs=%d lists=%d, want one install and at least one list", installs, lists)
	}
}

func TestEnsureDDIAlreadyInstalledSkipsInstall(t *testing.T) {
	resetDDIHooks(t)

	ddiEnsureTunnel = func(string) error { return nil }
	device := deviceWithServices(t, map[string]int{
		nativeAXServiceName: 1,
	})
	ddiGetDevice = func(string) (ios.DeviceEntry, error) { return device, nil }
	ddiRestoreDir = func(_ context.Context) (string, error) { return "/restore", nil }

	mounter := &fakeCryptexMounter{
		cryptexes: func() []imagemounter.RemoteCryptex {
			return []imagemounter.RemoteCryptex{{Identifier: "com.apple.MobileAsset.DDI", Version: "27.5.x"}}
		},
		mount: func(string) error {
			t.Fatalf("MountImage ran although the DDI cryptex was already installed")
			return nil
		},
	}
	ddiNewCryptexMounter = func(ios.DeviceEntry) (ddiCryptexMounter, error) { return mounter, nil }

	if err := EnsureDDI("udid"); err != nil {
		t.Fatalf("EnsureDDI with the DDI already installed: %v", err)
	}
}

func TestEnsureDDIFailureEntersBackoff(t *testing.T) {
	resetDDIHooks(t)

	ddiEnsureTunnel = func(string) error { return nil }
	device := deviceWithServices(t, map[string]int{
		nativeAXServiceName: 1,
	})
	ddiGetDevice = func(string) (ios.DeviceEntry, error) { return device, nil }
	ddiRestoreDir = func(_ context.Context) (string, error) { return "/restore", nil }
	ddiNewCryptexMounter = func(ios.DeviceEntry) (ddiCryptexMounter, error) {
		return &fakeCryptexMounter{
			cryptexes: func() []imagemounter.RemoteCryptex { return nil },
			mount:     func(string) error { return errors.New("device is not eligible for the requested build") },
		}, nil
	}

	first := EnsureDDI("udid")
	if first == nil || !strings.Contains(first.Error(), "cryptexd install failed") {
		t.Fatalf("first EnsureDDI = %v, want the install failure", first)
	}

	// The retry window suppresses a second full attempt.
	second := EnsureDDI("udid")
	if second == nil || !strings.Contains(second.Error(), "failed recently") {
		t.Fatalf("second EnsureDDI = %v, want the backoff message", second)
	}

	// An expired window retries.
	ddiMu.Lock()
	ddiAttempts["udid"] = time.Now().Add(-time.Second)
	ddiMu.Unlock()
	third := EnsureDDI("udid")
	if third == nil || strings.Contains(third.Error(), "failed recently") {
		t.Fatalf("EnsureDDI after the window = %v, want a fresh attempt", third)
	}
}

func TestEnsureDDIRequiresTunnel(t *testing.T) {
	resetDDIHooks(t)
	origTunnel := ddiEnsureTunnel
	ddiEnsureTunnel = func(string) error { return errors.New("tunnel refused") }
	t.Cleanup(func() { ddiEnsureTunnel = origTunnel })

	err := EnsureDDI("udid")
	if err == nil || !strings.Contains(err.Error(), "userspace tunnel") {
		t.Fatalf("EnsureDDI without a tunnel = %v", err)
	}
}

func TestEnsureDDISkipsWhenServicesComplete(t *testing.T) {
	resetDDIHooks(t)

	ddiEnsureTunnel = func(string) error { return nil }
	device := deviceWithServices(t, map[string]int{
		nativeAXServiceName: 1, nativeAppServiceName: 2, nativeDisplayServiceName: 3,
		nativePasteboardService: 4, nativeUniversalHIDName: 5, nativeIndigoHIDName: 6,
	})
	ddiGetDevice = func(string) (ios.DeviceEntry, error) { return device, nil }
	ddiRestoreDir = func(_ context.Context) (string, error) {
		t.Fatalf("RestoreDir called although every RSD service is present")
		return "", nil
	}
	ddiNewCryptexMounter = func(ios.DeviceEntry) (ddiCryptexMounter, error) {
		t.Fatalf("cryptexd was contacted although every RSD service is present")
		return nil, nil
	}

	if err := EnsureDDI("udid"); err != nil {
		t.Fatalf("EnsureDDI on a complete device: %v", err)
	}
}

func TestEnsureDDIConcurrentCallsInstallOnce(t *testing.T) {
	resetDDIHooks(t)

	ddiEnsureTunnel = func(string) error { return nil }
	device := deviceWithServices(t, map[string]int{
		nativeAXServiceName: 1,
	})
	ddiGetDevice = func(string) (ios.DeviceEntry, error) { return device, nil }
	ddiRestoreDir = func(_ context.Context) (string, error) { return "/restore", nil }

	started := make(chan struct{})
	release := make(chan struct{})
	var once sync.Once
	var installs int
	var mu sync.Mutex
	ddiNewCryptexMounter = func(ios.DeviceEntry) (ddiCryptexMounter, error) {
		return &fakeCryptexMounter{
			cryptexes: func() []imagemounter.RemoteCryptex { return nil },
			mount: func(string) error {
				mu.Lock()
				installs++
				mu.Unlock()
				once.Do(func() { close(started) })
				<-release
				return nil
			},
		}, nil
	}

	const callers = 8
	results := make(chan error, callers)
	for i := 0; i < callers; i++ {
		go func() {
			results <- EnsureDDI("udid")
		}()
	}
	<-started
	// Give the other callers time to reach EnsureDDI and wait on the
	// in-flight install instead of starting their own.
	time.Sleep(50 * time.Millisecond)
	close(release)
	for i := 0; i < callers; i++ {
		if err := <-results; err != nil {
			t.Fatalf("concurrent EnsureDDI: %v", err)
		}
	}
	mu.Lock()
	defer mu.Unlock()
	if installs != 1 {
		t.Fatalf("concurrent EnsureDDI ran %d installs, want 1", installs)
	}
}

func TestEnsureDDIInstallHintNamesNeeds(t *testing.T) {
	hint := ddiInstallHint([]string{nativeAppServiceName, nativeDisplayServiceName})
	for _, want := range []string{nativeAppServiceName, nativeDisplayServiceName, ddiCryptexService, "gs.apple.com", "Developer Mode"} {
		if !strings.Contains(hint, want) {
			t.Fatalf("hint %q does not mention %s", hint, want)
		}
	}
}

// fakeCryptexMounter records the install flow without a device.
type fakeCryptexMounter struct {
	cryptexes func() []imagemounter.RemoteCryptex
	mount     func(imagePath string) error
	closeErr  error
}

func (f *fakeCryptexMounter) ListCryptexes() ([]imagemounter.RemoteCryptex, error) {
	return f.cryptexes(), nil
}

func (f *fakeCryptexMounter) MountImage(imagePath string) error { return f.mount(imagePath) }

func (f *fakeCryptexMounter) Close() error { return f.closeErr }

func TestEnsureDeviceLockedTriggersDDIOnMissingServices(t *testing.T) {
	resetDDIHooks(t)

	// The bridge hooks (nativeEnsureTunnel / nativeGetDevice) call through to
	// the parent package at runtime; stub them like the other native tests.
	nativeEnsureTunnel = func(string) error { return nil }
	// First lookup: the DDI services are missing. After the install the
	// lookup reports everything present.
	calls := 0
	installed := false
	origDevice := nativeGetDevice
	nativeGetDevice = func(string) (ios.DeviceEntry, error) {
		calls++
		if !installed {
			return ios.DeviceEntry{
				Rsd: rsdWithPorts(map[string]int{ddiCryptexService: 60001, nativeAXServiceName: 1}),
			}, nil
		}
		return deviceWithServices(t, map[string]int{
			nativeAXServiceName: 1, nativeAppServiceName: 2, nativeDisplayServiceName: 3,
			nativePasteboardService: 4, nativeUniversalHIDName: 5, nativeIndigoHIDName: 6,
		}), nil
	}
	t.Cleanup(func() { nativeGetDevice = origDevice })

	var installCalls int
	var mu sync.Mutex
	origEnsure := nativeEnsureDDI
	nativeEnsureDDI = func(udid string) error {
		mu.Lock()
		installCalls++
		mu.Unlock()
		installed = true
		return nil
	}
	t.Cleanup(func() { nativeEnsureDDI = origEnsure })

	client := &iosNativeClient{udid: "ddi-trigger"}
	if _, err := client.ensureDeviceLocked(); err != nil {
		t.Fatalf("ensureDeviceLocked: %v", err)
	}
	mu.Lock()
	defer mu.Unlock()
	if installCalls != 1 {
		t.Fatalf("install calls = %d, want 1", installCalls)
	}
	if calls < 2 {
		t.Fatalf("device lookups = %d, want at least the post-install refresh", calls)
	}
}

func TestEnsureDeviceLockedFailsWithoutFallbackWhenInstallImpossible(t *testing.T) {
	resetDDIHooks(t)

	nativeEnsureTunnel = func(string) error { return nil }
	origDevice := nativeGetDevice
	nativeGetDevice = func(string) (ios.DeviceEntry, error) {
		// cryptexd advertised but the install itself keeps failing.
		return ios.DeviceEntry{
			Rsd: rsdWithPorts(map[string]int{ddiCryptexService: 60001, nativeAXServiceName: 1}),
		}, nil
	}
	t.Cleanup(func() { nativeGetDevice = origDevice })

	origEnsure := nativeEnsureDDI
	nativeEnsureDDI = func(string) error { return errors.New("Apple TSS is unreachable") }
	t.Cleanup(func() { nativeEnsureDDI = origEnsure })

	client := &iosNativeClient{udid: "ddi-fail"}
	_, err := client.ensureDeviceLocked()
	if err == nil {
		t.Fatalf("ensureDeviceLocked succeeded although the install failed")
	}
	for _, want := range []string{"Apple TSS is unreachable", "WebDriverAgent"} {
		if !strings.Contains(err.Error(), want) {
			t.Fatalf("error %q does not mention %s", err, want)
		}
	}
}

func TestEnsureDeviceLockedReportsInstallErrorsWhenCryptexdMissing(t *testing.T) {
	resetDDIHooks(t)

	nativeEnsureTunnel = func(string) error { return nil }
	origDevice := nativeGetDevice
	// A device without the tunnel at all: not even cryptexd is advertised.
	nativeGetDevice = func(string) (ios.DeviceEntry, error) {
		return ios.DeviceEntry{Rsd: rsdWithPorts(map[string]int{nativeAXServiceName: 1})}, nil
	}
	t.Cleanup(func() { nativeGetDevice = origDevice })

	origEnsure := nativeEnsureDDI
	nativeEnsureDDI = func(string) error { return errors.New("boom") }
	t.Cleanup(func() { nativeEnsureDDI = origEnsure })

	client := &iosNativeClient{udid: "ddi-none"}
	_, err := client.ensureDeviceLocked()
	if err == nil {
		t.Fatalf("ensureDeviceLocked succeeded although no developer services exist")
	}
	hint := ddiInstallHint([]string{nativeAppServiceName})
	// The install failure and the guidance must both be present; the hint
	// itself is computed from the full missing list, so compare the stable
	// fragments instead of the exact rendering.
	for _, want := range []string{"boom", "Developer Mode", "gs.apple.com", "no WebDriverAgent fallback"} {
		if !strings.Contains(err.Error(), want) {
			t.Fatalf("error %q does not mention %s", err, want)
		}
	}
	if hint == "" {
		t.Fatalf("install hint is empty")
	}
}
