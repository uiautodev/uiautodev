package webserver

import (
	"testing"
	"time"

	"github.com/uiautodev/uiautodev/webserver/device"
)

// releaseCountingDevice records how often the cache closed the forwarding port.
type releaseCountingDevice struct {
	*device.DemoDevice
	releases int
}

func (d *releaseCountingDevice) ReleaseDeviceConnect() error {
	d.releases++
	return nil
}

func newTestCacheItem(t *testing.T, deviceID string, deadline time.Time) (*deviceCacheItem, *releaseCountingDevice) {
	t.Helper()
	fake := &releaseCountingDevice{DemoDevice: device.NewDemoDevice(deviceID)}
	return &deviceCacheItem{
		device:   &device.DeviceWrapper{Device: fake},
		deadline: deadline,
		timeout:  time.Hour,
		deviceID: deviceID,
	}, fake
}

func TestDeviceCacheReusesPortForSameIdentity(t *testing.T) {
	dm := NewDeviceCacheManager()

	first, err := dm.GetDevice("d-test", "alice", time.Hour)
	if err != nil {
		t.Fatalf("first GetDevice failed: %v", err)
	}
	again, err := dm.GetDevice("d-test", "alice", time.Hour)
	if err != nil {
		t.Fatalf("second GetDevice failed: %v", err)
	}
	if first != again {
		t.Fatalf("same identity should reuse the cached device")
	}
}

func TestDeviceCacheNewIdentityClosesPreviousPort(t *testing.T) {
	dm := NewDeviceCacheManager()
	key := deviceCacheKey("d-test", "alice")
	oldItem, oldDevice := newTestCacheItem(t, "d-test", time.Now().Add(time.Hour))
	dm.cache.Store(key, oldItem)

	got, err := dm.GetDevice("d-test", "bob", time.Hour)
	if err != nil {
		t.Fatalf("GetDevice for bob failed: %v", err)
	}
	if oldDevice.releases != 1 {
		t.Fatalf("expected alice's port to be closed once, got %d", oldDevice.releases)
	}
	if _, ok := dm.cache.Load(key); ok {
		t.Fatalf("alice's cache entry should be gone")
	}
	if actual, ok := dm.cache.Load(deviceCacheKey("d-test", "bob")); !ok || actual.(*deviceCacheItem).device != got {
		t.Fatalf("bob's cache entry should hold the new device")
	}
}

func TestDeviceCacheReleaseDeviceClosesEveryIdentity(t *testing.T) {
	dm := NewDeviceCacheManager()
	aliceItem, aliceDevice := newTestCacheItem(t, "d-test", time.Now().Add(time.Hour))
	bobItem, bobDevice := newTestCacheItem(t, "d-test", time.Now().Add(time.Hour))
	dm.cache.Store(deviceCacheKey("d-test", "alice"), aliceItem)
	dm.cache.Store(deviceCacheKey("d-test", "bob"), bobItem)

	dm.ReleaseDevice("d-test")

	if aliceDevice.releases != 1 || bobDevice.releases != 1 {
		t.Fatalf("expected both ports closed, got alice=%d bob=%d", aliceDevice.releases, bobDevice.releases)
	}
}

func TestDeviceCacheCleanupKeepsOccupiedPort(t *testing.T) {
	useTempConfig(t)
	dm := NewDeviceCacheManager()
	dm.hasSessions = func(deviceID string) bool { return deviceID == "d-test" }
	key := deviceCacheKey("d-test", "alice")
	item, fake := newTestCacheItem(t, "d-test", time.Now().Add(-time.Minute))
	dm.cache.Store(key, item)

	dm.cleanupExpiredDevices()

	if fake.releases != 0 {
		t.Fatalf("occupied device must keep its port, got %d releases", fake.releases)
	}
	if item.expired(time.Now()) {
		t.Fatalf("occupied cache entry should have been renewed")
	}
	if _, ok := dm.cache.Load(key); !ok {
		t.Fatalf("occupied cache entry must survive the cleanup")
	}
}

func TestDeviceCacheCleanupReleasesUnoccupiedPort(t *testing.T) {
	useTempConfig(t)
	dm := NewDeviceCacheManager()
	dm.hasSessions = func(string) bool { return false }
	key := deviceCacheKey("d-test", "alice")
	item, fake := newTestCacheItem(t, "d-test", time.Now().Add(-time.Minute))
	dm.cache.Store(key, item)

	dm.cleanupExpiredDevices()

	if fake.releases != 1 {
		t.Fatalf("expected the expired port to close once, got %d", fake.releases)
	}
	if _, ok := dm.cache.Load(key); ok {
		t.Fatalf("expired cache entry should be gone")
	}
}

// TestDeviceCacheIdleReleaseClosesEveryOwner checks the path the presence
// sweeper drives: after the grace period, onIdle releases the device and every
// cached identity loses its forwarding port.
func TestDeviceCacheIdleReleaseClosesEveryOwner(t *testing.T) {
	dm := NewDeviceCacheManager()
	aliceItem, aliceDevice := newTestCacheItem(t, "d-test", time.Now().Add(time.Hour))
	bobItem, bobDevice := newTestCacheItem(t, "d-test", time.Now().Add(time.Hour))
	dm.cache.Store(deviceCacheKey("d-test", "alice"), aliceItem)
	dm.cache.Store(deviceCacheKey("d-test", "bob"), bobItem)

	manager := newTestPresenceManager(t)
	manager.onIdle = func(deviceID string) { dm.ReleaseDevice(deviceID) }
	now := time.Now()
	manager.now = func() time.Time { return now }

	alice := testIdentity("anon:alice", "sess-a")
	if _, err := manager.Acquire("d-test", alice, AccessModeControl, false, "ip", "ua"); err != nil {
		t.Fatalf("acquire failed: %v", err)
	}
	manager.Release("d-test", alice.SessionID)
	manager.sweep(now.Add(releaseGrace + time.Second))

	if aliceDevice.releases != 1 || bobDevice.releases != 1 {
		t.Fatalf("expected the idle release to close every port, got alice=%d bob=%d", aliceDevice.releases, bobDevice.releases)
	}
}
