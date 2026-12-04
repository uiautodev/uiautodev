package webserver

import (
	"errors"
	"testing"

	"github.com/uiautodev/uiautodev/webserver/device"
)

func TestDeviceExistsInInventory(t *testing.T) {
	previous := listDeviceSerials
	t.Cleanup(func() { listDeviceSerials = previous })
	listDeviceSerials = func(deviceType device.DeviceType) ([]string, error) {
		if deviceType != device.Android {
			t.Fatalf("unexpected device type %s", deviceType)
		}
		return []string{"SERIAL"}, nil
	}

	if ok, err := deviceExistsInInventory("a-SERIAL"); err != nil || !ok {
		t.Fatalf("connected device must exist: ok=%v err=%v", ok, err)
	}
	if ok, err := deviceExistsInInventory("a-MISSING"); err != nil || ok {
		t.Fatalf("unknown serial must not exist: ok=%v err=%v", ok, err)
	}
	if ok, err := deviceExistsInInventory("not-a-device"); err != nil || ok {
		t.Fatalf("invalid device ID must not exist: ok=%v err=%v", ok, err)
	}
}

func TestDeviceExistsInInventoryPropagatesListError(t *testing.T) {
	previous := listDeviceSerials
	t.Cleanup(func() { listDeviceSerials = previous })
	wantErr := errors.New("adb unavailable")
	listDeviceSerials = func(device.DeviceType) ([]string, error) {
		return nil, wantErr
	}

	ok, err := deviceExistsInInventory("a-SERIAL")
	if ok || !errors.Is(err, wantErr) {
		t.Fatalf("a listing failure must be reported: ok=%v err=%v", ok, err)
	}
}

func TestDeviceInventoryCachesPlatformList(t *testing.T) {
	previous := listDeviceSerials
	t.Cleanup(func() { listDeviceSerials = previous })
	calls := 0
	listDeviceSerials = func(device.DeviceType) ([]string, error) {
		calls++
		return []string{"SERIAL", "OTHER"}, nil
	}

	inv := newDeviceInventory()
	for _, deviceID := range []string{"a-SERIAL", "a-OTHER", "a-MISSING"} {
		if _, err := inv.exists(deviceID); err != nil {
			t.Fatalf("check %s: %v", deviceID, err)
		}
	}
	if calls != 1 {
		t.Fatalf("one batch inventory must enumerate the platform once, got %d calls", calls)
	}
}
