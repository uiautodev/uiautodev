package ios

import (
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/uiautodev/uiautodev/webserver/device/internal/core"
	"github.com/uiautodev/uiautodev/webserver/device/ios/iosnative"
)

type fakeKeyPress struct {
	key   iosnative.KeyName
	meta  iosnative.MetaState
	start time.Time
	end   time.Time
}

type fakeKeyNativeControl struct {
	iosnative.NativeControl

	mu         sync.Mutex
	calls      int
	active     int
	presses    []fakeKeyPress
	firstDelay time.Duration

	firstEntered chan struct{}
	releaseFirst chan struct{}
	overlap      chan struct{}
	overlapOnce  sync.Once
}

func (f *fakeKeyNativeControl) Ensure() error { return nil }

func (f *fakeKeyNativeControl) PressKey(key iosnative.KeyName, meta iosnative.MetaState) error {
	f.mu.Lock()
	f.calls++
	call := f.calls
	f.active++
	if f.active > 1 && f.overlap != nil {
		f.overlapOnce.Do(func() { close(f.overlap) })
	}
	start := time.Now()
	f.mu.Unlock()

	if call == 1 && f.firstEntered != nil {
		close(f.firstEntered)
	}
	if call == 1 && f.releaseFirst != nil {
		<-f.releaseFirst
	}
	if call == 1 && f.firstDelay > 0 {
		time.Sleep(f.firstDelay)
	}

	f.mu.Lock()
	f.presses = append(f.presses, fakeKeyPress{key: key, meta: meta, start: start, end: time.Now()})
	f.active--
	f.mu.Unlock()
	return nil
}

func stubPhysicalIOSVersion(t *testing.T, version string) {
	t.Helper()
	origLookup := iosPhysicalInfoLookup
	iosPhysicalInfoLookup = func(string) iosPhysicalInfo { return iosPhysicalInfo{version: version} }
	resetIOSVersionCacheForTest()
	t.Cleanup(func() {
		iosPhysicalInfoLookup = origLookup
		resetIOSVersionCacheForTest()
	})
}

func TestIOSInfoKeyCapabilities(t *testing.T) {
	stubPhysicalIOSVersion(t, "26.4")
	oldPhysical := (&IOSDevice{udid: "00008110-000A1C2E0A88801E"}).Info()
	if oldPhysical.Props["recents"] != true {
		t.Errorf("old physical recents = %v, want true", oldPhysical.Props["recents"])
	}
	if oldPhysical.Props["power_button"] == true {
		t.Error("old physical device should not report power_button support")
	}

	stubPhysicalIOSVersion(t, "27.0")
	newPhysical := (&IOSDevice{udid: "00008110-000A1C2E0A88801E"}).Info()
	if newPhysical.Props["recents"] != true || newPhysical.Props["power_button"] != true {
		t.Errorf("iOS 27 physical props = %v, want recents and power_button", newPhysical.Props)
	}
	if newPhysical.Props["stream_touch"] != true {
		t.Errorf("iOS 27 physical stream_touch = %v, want true", newPhysical.Props["stream_touch"])
	}

	simUDID := "55555555-5555-5555-5555-555555555555"
	iosOSVersionCacheMu.Lock()
	iosOSVersionCache["simulator:"+simUDID] = iosOSVersionCacheEntry{version: "27.0", expires: time.Now().Add(time.Minute)}
	iosOSVersionCacheMu.Unlock()
	t.Cleanup(resetIOSVersionCacheForTest)
	simulator := (&IOSDevice{udid: simUDID, simulator: true}).Info()
	if simulator.Props["recents"] != true || simulator.Props["power_button"] != true {
		t.Errorf("simulator props = %v, want recents and power_button", simulator.Props)
	}

	t.Setenv("VPHONE_BUNDLE_DIR", t.TempDir())
	t.Setenv("VPHONE_LIBRARY_ROOT", t.TempDir())
	vphone := (&IOSDevice{udid: "vphone-key-props", vphone: true}).Info()
	if vphone.Props["recents"] != true || vphone.Props["power_button"] != true {
		t.Errorf("vphone props = %v, want recents and power_button", vphone.Props)
	}
}

func TestIOSPressKeyRecentsDoublePressesHome(t *testing.T) {
	stubPhysicalIOSVersion(t, "27.0")
	origInterval := iosHomePressInterval
	iosHomePressInterval = 30 * time.Millisecond
	t.Cleanup(func() { iosHomePressInterval = origInterval })

	fake := &fakeKeyNativeControl{firstDelay: 60 * time.Millisecond}
	device := &IOSDevice{udid: "udid-recents-interval", nativeCtl: fake}
	if err := device.PressKey(core.KeyRecents, core.MetaNone); err != nil {
		t.Fatalf("PressKey(recents) error: %v", err)
	}
	if len(fake.presses) != 2 {
		t.Fatalf("got %d presses, want 2: %+v", len(fake.presses), fake.presses)
	}
	for i, press := range fake.presses {
		if press.key != iosnative.KeyHome || press.meta != iosnative.MetaNone {
			t.Errorf("press %d = %s (%v), want home", i, press.key, press.meta)
		}
	}
	// The interval starts after the first press finishes, so a slow first
	// request does not shorten the gap between the two Home presses.
	gap := fake.presses[1].start.Sub(fake.presses[0].end)
	if gap < iosHomePressInterval*3/4 {
		t.Errorf("gap between home presses = %v, want at least %v after first press", gap, iosHomePressInterval)
	}
}

func TestIOSPressKeyRecentsRejectsModifiers(t *testing.T) {
	stubPhysicalIOSVersion(t, "27.0")
	fake := &fakeKeyNativeControl{}
	device := &IOSDevice{udid: "udid-recents-meta", nativeCtl: fake}
	if err := device.PressKey(core.KeyRecents, core.MetaShift); err == nil {
		t.Fatal("PressKey(recents, shift) succeeded, want error")
	}
	if len(fake.presses) != 0 {
		t.Errorf("got %d presses, want none", len(fake.presses))
	}
}

func TestIOSPressKeyHomePressesStaySeparated(t *testing.T) {
	stubPhysicalIOSVersion(t, "27.0")
	origInterval := iosHomePressInterval
	iosHomePressInterval = 25 * time.Millisecond
	t.Cleanup(func() { iosHomePressInterval = origInterval })

	fake := &fakeKeyNativeControl{}
	device := &IOSDevice{udid: "udid-home-spacing", nativeCtl: fake}
	if err := device.PressKey(core.KeyHome, core.MetaNone); err != nil {
		t.Fatalf("PressKey(home) error: %v", err)
	}
	if err := device.PressKey(core.KeyRecents, core.MetaNone); err != nil {
		t.Fatalf("PressKey(recents) error: %v", err)
	}
	if len(fake.presses) != 3 {
		t.Fatalf("got %d presses, want 3: %+v", len(fake.presses), fake.presses)
	}
	for i, press := range fake.presses {
		if press.key != iosnative.KeyHome {
			t.Errorf("press %d = %s, want home", i, press.key)
		}
	}
	for i := 1; i < len(fake.presses); i++ {
		gap := fake.presses[i].start.Sub(fake.presses[i-1].end)
		if gap < iosHomePressInterval*3/4 {
			t.Errorf("gap before press %d = %v, want at least %v", i, gap, iosHomePressInterval)
		}
	}
}

func TestIOSPressKeyRecentsSerializesPerSerial(t *testing.T) {
	stubPhysicalIOSVersion(t, "27.0")
	origInterval := iosHomePressInterval
	iosHomePressInterval = 0
	t.Cleanup(func() { iosHomePressInterval = origInterval })

	fake := &fakeKeyNativeControl{
		firstEntered: make(chan struct{}),
		releaseFirst: make(chan struct{}),
		overlap:      make(chan struct{}),
	}
	const udid = "udid-recents-serial"
	first := &IOSDevice{udid: udid, nativeCtl: fake}
	second := &IOSDevice{udid: udid, nativeCtl: fake}
	errs := make(chan error, 2)
	go func() { errs <- first.PressKey(core.KeyRecents, core.MetaNone) }()
	<-fake.firstEntered
	started := make(chan struct{})
	go func() {
		close(started)
		errs <- second.PressKey(core.KeyRecents, core.MetaNone)
	}()
	<-started

	select {
	case <-fake.overlap:
		t.Fatal("recents sequences overlapped on the same device")
	case <-time.After(50 * time.Millisecond):
	}
	close(fake.releaseFirst)
	for i := 0; i < 2; i++ {
		if err := <-errs; err != nil {
			t.Fatalf("PressKey(recents) error: %v", err)
		}
	}
	if len(fake.presses) != 4 {
		t.Fatalf("got %d presses, want 4", len(fake.presses))
	}
	for i, press := range fake.presses {
		if press.key != iosnative.KeyHome {
			t.Errorf("press %d = %s, want home", i, press.key)
		}
	}
}

func TestIOSPressKeyHomeWaitsForRecentsSequence(t *testing.T) {
	stubPhysicalIOSVersion(t, "27.0")
	origInterval := iosHomePressInterval
	iosHomePressInterval = 20 * time.Millisecond
	t.Cleanup(func() { iosHomePressInterval = origInterval })

	fake := &fakeKeyNativeControl{
		firstEntered: make(chan struct{}),
		releaseFirst: make(chan struct{}),
		overlap:      make(chan struct{}),
	}
	const udid = "udid-home-waits"
	recents := &IOSDevice{udid: udid, nativeCtl: fake}
	home := &IOSDevice{udid: udid, nativeCtl: fake}
	errs := make(chan error, 2)
	go func() { errs <- recents.PressKey(core.KeyRecents, core.MetaNone) }()
	<-fake.firstEntered
	started := make(chan struct{})
	go func() {
		close(started)
		errs <- home.PressKey(core.KeyHome, core.MetaNone)
	}()
	<-started

	select {
	case <-fake.overlap:
		t.Fatal("home press overlapped the recents sequence")
	case <-time.After(50 * time.Millisecond):
	}
	close(fake.releaseFirst)
	for i := 0; i < 2; i++ {
		if err := <-errs; err != nil {
			t.Fatalf("PressKey error: %v", err)
		}
	}
	if len(fake.presses) != 3 {
		t.Fatalf("got %d presses, want 3", len(fake.presses))
	}
	gap := fake.presses[2].start.Sub(fake.presses[1].end)
	if gap < iosHomePressInterval*3/4 {
		t.Errorf("gap after recents = %v, want at least %v", gap, iosHomePressInterval)
	}
}

func TestIOSPressKeyHomeLockTimeout(t *testing.T) {
	stubPhysicalIOSVersion(t, "27.0")
	origInterval := iosHomePressInterval
	iosHomePressInterval = 0
	t.Cleanup(func() { iosHomePressInterval = origInterval })
	origTimeout := iosHomePressLockTimeout
	iosHomePressLockTimeout = 30 * time.Millisecond
	t.Cleanup(func() { iosHomePressLockTimeout = origTimeout })

	fake := &fakeKeyNativeControl{
		firstEntered: make(chan struct{}),
		releaseFirst: make(chan struct{}),
	}
	device := &IOSDevice{udid: "udid-home-lock-timeout", nativeCtl: fake}
	recentsErr := make(chan error, 1)
	go func() { recentsErr <- device.PressKey(core.KeyRecents, core.MetaNone) }()
	<-fake.firstEntered

	// Non-Home keys do not wait for the Home press lock.
	if err := device.PressKey(core.KeyPower, core.MetaNone); err != nil {
		t.Fatalf("PressKey(power) while recents is blocked: %v", err)
	}
	err := device.PressKey(core.KeyHome, core.MetaNone)
	if err == nil || !strings.Contains(err.Error(), "timed out") {
		t.Fatalf("PressKey(home) error = %v, want a readable timeout", err)
	}
	fake.mu.Lock()
	pressesWhileBlocked := len(fake.presses)
	fake.mu.Unlock()
	if pressesWhileBlocked != 1 {
		t.Fatalf("got %d presses while recents blocked, want only the power press", pressesWhileBlocked)
	}

	close(fake.releaseFirst)
	if err := <-recentsErr; err != nil {
		t.Fatalf("PressKey(recents) error: %v", err)
	}
	if err := device.PressKey(core.KeyHome, core.MetaNone); err != nil {
		t.Fatalf("PressKey(home) after recents finished: %v", err)
	}
}

func TestIOSPressKeyPowerDispatchesToNativeControl(t *testing.T) {
	stubPhysicalIOSVersion(t, "27.0")
	fake := &fakeKeyNativeControl{}
	device := &IOSDevice{udid: "udid-power-native", nativeCtl: fake}
	if err := device.PressKey(core.KeyPower, core.MetaNone); err != nil {
		t.Fatalf("PressKey(power) error: %v", err)
	}
	if len(fake.presses) != 1 || fake.presses[0].key != iosnative.KeyPower {
		t.Fatalf("presses = %+v, want one power press", fake.presses)
	}
}

func TestDevicekitPowerButtonMapping(t *testing.T) {
	button, ok := devicekitHardwareButton(core.KeyPower)
	if !ok || button != "lock" {
		t.Errorf("devicekitHardwareButton(power) = %q, %v, want lock", button, ok)
	}
}
