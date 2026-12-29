package device

import "testing"

func TestNormalizePlatform(t *testing.T) {
	if got := NormalizePlatform(MyT.String()); got != "android" {
		t.Fatalf("NormalizePlatform(myt) = %q, want android", got)
	}
	if got := NormalizePlatform("ios"); got != "ios" {
		t.Fatalf("NormalizePlatform(ios) = %q, want ios", got)
	}
}

func TestDeviceKindForSerial(t *testing.T) {
	cases := []struct {
		deviceType DeviceType
		serial     string
		want       DeviceKind
	}{
		{MyT, "192.168.10.200:cloud1", DeviceKindMyT},
		{Demo, "demo", DeviceKindDemo},
		{Android, "emulator-5554", DeviceKindEmulator},
		{Android, "R58M123", DeviceKindPhysical},
		{IOS, "18D3CC49-93D4-404A-9213-2B3799F38DF0", DeviceKindSimulator},
		{IOS, "00008110-000A1C2E0A88801E", DeviceKindPhysical},
		{HarmonyOS, "hdc-serial", ""},
	}
	for _, tc := range cases {
		if got := DeviceKindForSerial(tc.deviceType, tc.serial); got != tc.want {
			t.Errorf("DeviceKindForSerial(%s, %q) = %q, want %q", tc.deviceType, tc.serial, got, tc.want)
		}
	}
}

func TestDeviceKindFromProps(t *testing.T) {
	cases := []struct {
		platform string
		id       string
		props    map[string]any
		want     DeviceKind
	}{
		{"myt", "m-192.168.10.200:cloud1", map[string]any{}, DeviceKindMyT},
		{"android", "m-192.168.10.200:cloud1", map[string]any{}, DeviceKindMyT},
		{"android", "a-abc", map[string]any{"emulator": true}, DeviceKindEmulator},
		{"android", "a-abc", map[string]any{"emulator": false}, DeviceKindPhysical},
		{"android", "a-abc", map[string]any{"serial": "emulator-5554"}, DeviceKindEmulator},
		{"ios", "i-abc", map[string]any{"vphone": true}, DeviceKindVPhone},
		{"ios", "i-abc", map[string]any{"simulator": true}, DeviceKindSimulator},
		{"ios", "i-abc", map[string]any{"udid": "abc"}, DeviceKindPhysical},
		{"demo", "d-demo", map[string]any{}, DeviceKindDemo},
		{"harmony", "h-abc", map[string]any{}, ""},
	}
	for _, tc := range cases {
		if got := DeviceKindFromProps(tc.platform, tc.id, tc.props); got != tc.want {
			t.Errorf("DeviceKindFromProps(%s, %q, %v) = %q, want %q", tc.platform, tc.id, tc.props, got, tc.want)
		}
	}
}

func TestDeviceKindValid(t *testing.T) {
	for _, kind := range []DeviceKind{
		DeviceKindPhysical, DeviceKindEmulator, DeviceKindSimulator, DeviceKindVPhone, DeviceKindCloudphone, DeviceKindDemo, DeviceKindMyT,
	} {
		if !kind.Valid() {
			t.Errorf("%q should be valid", kind)
		}
	}
	if DeviceKind("bogus").Valid() {
		t.Error("bogus kind must not be valid")
	}
}
