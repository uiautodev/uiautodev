package android

import (
	"testing"

	"github.com/codeskyblue/go-adbkit/adb"
	"github.com/uiautodev/uiautodev/webserver/device/internal/core"
)

// getTestDevice returns a connected Android device for testing.
// Skips the test if no device is connected.
func getTestDevice(t *testing.T) *AndroidDevice {
	t.Helper()
	client := getAdbClient()
	d := client.Device(adb.AnyDevice())
	serial, err := d.Serial()
	if err != nil {
		t.Skipf("no device connected: %v", err)
	}
	return NewAndroidDevice(serial)
}

func TestAndroidDeviceInfo(t *testing.T) {
	device := getTestDevice(t)
	info := device.Info()

	// check info.ID is not empty
	if info.ID == "" {
		t.Errorf("info.ID should not be empty")
	}
	// check info.ID starts with "a-"
	if info.ID[0:2] != "a-" {
		t.Errorf("info.ID should start with 'a-', got %s", info.ID)
	}
	// check info.Platform is "android"
	if info.Platform != "android" {
		t.Errorf("info.Platform should be 'android', got %s", info.Platform)
	}
	// check info.Props is not nil
	if info.Props == nil {
		t.Errorf("info.Props should not be nil")
	}
	// check serial in props
	if serial, ok := info.Props["serial"]; !ok || serial != "" {
		t.Logf("info.Props['serial'] = %v", serial)
	}
}

func TestAndroidOSVersion(t *testing.T) {
	tests := []struct {
		name  string
		props map[string]string
		want  string
	}{
		{"release", map[string]string{"ro.build.version.release": "14"}, "14"},
		{"trimmed", map[string]string{"ro.build.version.release": " 13 "}, "13"},
		{"sdk fallback", map[string]string{"ro.build.version.sdk": "34"}, "34"},
		{"missing", map[string]string{}, ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := androidOSVersion(tt.props); got != tt.want {
				t.Errorf("androidOSVersion() = %q, want %q", got, tt.want)
			}
		})
	}
}

func TestAndroidKeyName(t *testing.T) {
	tests := []struct {
		input     core.KeyName
		want      string
		wantError bool
	}{
		{core.KeyHome, "KEYCODE_HOME", false},
		{core.KeyBack, "KEYCODE_BACK", false},
		{core.KeyMenu, "KEYCODE_MENU", false},
		{core.KeyRecents, "KEYCODE_APP_SWITCH", false},
		{core.KeyVolumeUp, "KEYCODE_VOLUME_UP", false},
		{core.KeyTab, "KEYCODE_TAB", false},
		{core.KeySpace, "KEYCODE_SPACE", false},
		{core.KeyEnter, "KEYCODE_ENTER", false},
		{core.KeyEscape, "KEYCODE_ESCAPE", false},
		{core.KeyBackspace, "KEYCODE_DEL", false},
		{core.KeyDelete, "KEYCODE_FORWARD_DEL", false},
		{core.KeyDpadUp, "KEYCODE_DPAD_UP", false},
		{core.KeyDpadCenter, "KEYCODE_DPAD_CENTER", false},
		{core.KeyComma, "KEYCODE_COMMA", false},
		{core.KeyPlus, "KEYCODE_PLUS", false},
		{core.KeyAt, "KEYCODE_AT", false},
		{core.KeyName("a"), "KEYCODE_A", false},
		{core.KeyName("z"), "KEYCODE_Z", false},
		{core.KeyName("0"), "KEYCODE_0", false},
		{core.KeyName("9"), "KEYCODE_9", false},
		{core.KeyName(""), "", true},
		{core.KeyName("unknown"), "", true},
	}
	for _, tt := range tests {
		t.Run(string(tt.input), func(t *testing.T) {
			got, ok := androidKeyName(tt.input)
			if tt.wantError {
				if ok {
					t.Errorf("expected error for input %q", tt.input)
				}
				return
			}
			if !ok {
				t.Errorf("androidKeyName(%q) unexpected error", tt.input)
				return
			}
			if got != tt.want {
				t.Errorf("androidKeyName(%q) = %q, want %q", tt.input, got, tt.want)
			}
		})
	}
}

func TestAndroidDeviceGetOrientation(t *testing.T) {
	device := getTestDevice(t)
	orientation, err := device.GetOrientation()
	if err != nil {
		t.Errorf("GetOrientation failed: %v", err)
	}
	t.Logf("Device orientation: %d", orientation)
}

func TestAndroidDeviceGetScreenSize(t *testing.T) {
	device := getTestDevice(t)
	width, height, err := device.GetScreenSize()
	if err != nil {
		t.Errorf("GetScreenSize failed: %v", err)
	}
	t.Logf("Device screen size: %dx%d", width, height)

	// Basic sanity checks
	if width <= 0 {
		t.Errorf("width should be positive, got %d", width)
	}
	if height <= 0 {
		t.Errorf("height should be positive, got %d", height)
	}
	// Check for reasonable screen sizes (between 320x480 and 8K)
	if width < 320 || width > 7680 {
		t.Errorf("width %d seems unreasonable", width)
	}
	if height < 480 || height > 4320 {
		t.Errorf("height %d seems unreasonable", height)
	}
}

func TestAndroidDeviceAcquireReleaseConnect(t *testing.T) {
	device := getTestDevice(t)

	// Test AcquireDeviceConnect
	info, err := device.AcquireDeviceConnect()
	if err != nil {
		t.Errorf("AcquireDeviceConnect failed: %v", err)
	}
	t.Logf("Device connect info: type=%s, transport=%s, endpoint=%s", info.Type, info.Transport, info.Endpoint)

	// Verify info fields
	if info.Type != "tcp" {
		t.Errorf("expected Type 'tcp', got '%s'", info.Type)
	}
	if info.Transport != "adb" {
		t.Errorf("expected Transport 'adb', got '%s'", info.Transport)
	}
	if info.Endpoint == "" {
		t.Errorf("Endpoint should not be empty")
	}

	// Test that calling AcquireDeviceConnect again returns the same info
	info2, err := device.AcquireDeviceConnect()
	if err != nil {
		t.Errorf("second AcquireDeviceConnect failed: %v", err)
	}
	if info2.Endpoint != info.Endpoint {
		t.Errorf("second AcquireDeviceConnect should return same endpoint, got %s vs %s", info2.Endpoint, info.Endpoint)
	}

	// Test ReleaseDeviceConnect
	if released, err := device.ReleaseDeviceConnect(); err != nil || !released {
		t.Errorf("ReleaseDeviceConnect failed: released=%v err=%v", released, err)
	}

	// Test that calling ReleaseDeviceConnect again is safe and reports no port.
	if released, err := device.ReleaseDeviceConnect(); err != nil || released {
		t.Errorf("second ReleaseDeviceConnect should return false, nil, got released=%v err=%v", released, err)
	}

	// Test that we can acquire again after release
	info3, err := device.AcquireDeviceConnect()
	if err != nil {
		t.Errorf("AcquireDeviceConnect after release failed: %v", err)
	}
	if info3.Endpoint == "" {
		t.Errorf("Endpoint after re-acquire should not be empty")
	}

	// Clean up
	if released, err := device.ReleaseDeviceConnect(); err != nil || !released {
		t.Errorf("final ReleaseDeviceConnect failed: released=%v err=%v", released, err)
	}
}

func TestIsNetworkAndroidSerial(t *testing.T) {
	tests := []struct {
		serial string
		want   bool
	}{
		{"192.168.1.2:5555", true},
		{"10.0.0.1:5555", true},
		{"[::1]:5555", true},
		{"emulator-5554", false},
		{"R58M12345", false},
		{"192.168.1.2", false},
		{"host.local:5555", true},
		{":5555", false},
		{"192.168.1.2:notaport", false},
		{"192.168.1.2:70000", false},
	}
	for _, tt := range tests {
		if got := IsNetworkAndroidSerial(tt.serial); got != tt.want {
			t.Errorf("IsNetworkAndroidSerial(%q) = %v, want %v", tt.serial, got, tt.want)
		}
	}
}

func TestFilterAndroidSerials(t *testing.T) {
	serials := []string{"R58M12345", "emulator-5554", "192.168.1.2:5555", "10.0.0.1:5555"}

	got := filterAndroidSerials(serials, false)
	want := []string{"R58M12345", "emulator-5554"}
	if len(got) != len(want) {
		t.Fatalf("filterAndroidSerials(allowRemote=false) = %v, want %v", got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Errorf("filterAndroidSerials(allowRemote=false)[%d] = %q, want %q", i, got[i], want[i])
		}
	}

	got = filterAndroidSerials(serials, true)
	if len(got) != len(serials) {
		t.Fatalf("filterAndroidSerials(allowRemote=true) = %v, want %v", got, serials)
	}
	for i := range serials {
		if got[i] != serials[i] {
			t.Errorf("filterAndroidSerials(allowRemote=true)[%d] = %q, want %q", i, got[i], serials[i])
		}
	}
}

func TestSetAllowRemoteAndroid(t *testing.T) {
	t.Cleanup(func() { SetAllowRemoteAndroid(false) })
	SetAllowRemoteAndroid(true)
	if !AllowRemoteAndroid() {
		t.Fatal("AllowRemoteAndroid() = false after SetAllowRemoteAndroid(true)")
	}
	SetAllowRemoteAndroid(false)
	if AllowRemoteAndroid() {
		t.Fatal("AllowRemoteAndroid() = true after SetAllowRemoteAndroid(false)")
	}
}
