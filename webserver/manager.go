package webserver

import (
	"log/slog"
	"sync"
	"time"

	"github.com/uiautodev/uiautodev/webserver/device"
)

// deviceCacheItem is one cached device plus its release deadline. The mutex
// guards every field so the cleanup goroutine and request handlers do not race.
type deviceCacheItem struct {
	mu       sync.Mutex
	device   *device.DeviceWrapper
	deadline time.Time
	timeout  time.Duration
	deviceID string
}

func (item *deviceCacheItem) touch(now time.Time) {
	item.mu.Lock()
	item.deadline = now.Add(item.timeout)
	item.mu.Unlock()
}

func (item *deviceCacheItem) expired(now time.Time) bool {
	item.mu.Lock()
	defer item.mu.Unlock()
	return now.After(item.deadline)
}

type deviceCacheManager struct {
	cache sync.Map
	// hasSessions reports whether presence still holds a session on the device.
	// A nil hook means "not occupied"; tests replace it with a fake.
	hasSessions func(deviceID string) bool
}

// NewDeviceCacheManager returns an empty cache. The process-wide instance wires
// the presence hook and starts its cleanup loop in init, once every package
// variable (including the presence manager) is initialized; tests get a
// manager without a goroutine.
func NewDeviceCacheManager() *deviceCacheManager {
	return &deviceCacheManager{}
}

// deviceCacheKey scopes a cached forwarding port to the caller identity when
// presence is enabled. Reusing the port across identities would hand the next
// user the exact adb endpoint the previous user just released, so their
// sessions could interfere with each other.
func deviceCacheKey(deviceID, owner string) string {
	if owner == "" {
		return deviceID
	}
	return owner + "\x00" + deviceID
}

func (dm *deviceCacheManager) GetDevice(deviceId, owner string, timeout time.Duration) (*device.DeviceWrapper, error) {
	key := deviceCacheKey(deviceId, owner)
	if actual, ok := dm.cache.Load(key); ok {
		item := actual.(*deviceCacheItem)
		item.touch(time.Now())
		return item.device, nil
	}

	// Another identity still has this device cached: release its forwarding
	// port before opening a new one, so a new user never gets the previous
	// user's port.
	dm.releaseOwners(deviceId, key)

	dev, err := device.NewDevice(deviceId)
	if err != nil {
		return nil, err
	}
	now := time.Now()
	newItem := &deviceCacheItem{
		device:   dev,
		deadline: now.Add(timeout),
		timeout:  timeout,
		deviceID: deviceId,
	}
	actual, loaded := dm.cache.LoadOrStore(key, newItem)
	if loaded {
		item := actual.(*deviceCacheItem)
		item.touch(now)
		return item.device, nil
	}
	return dev, nil
}

func (dm *deviceCacheManager) ReleaseDevice(deviceId string) {
	dm.releaseOwners(deviceId, "")
}

// releaseOwners closes every cached forwarding port of a device except the one
// stored under keepKey (empty means all of them).
func (dm *deviceCacheManager) releaseOwners(deviceId, keepKey string) {
	dm.cache.Range(func(key, value any) bool {
		cacheKey := key.(string)
		if cacheKey == keepKey {
			return true
		}
		item := value.(*deviceCacheItem)
		if item.deviceID != deviceId {
			return true
		}
		if dm.cache.CompareAndDelete(cacheKey, item) {
			item.device.ReleaseDeviceConnect()
		}
		return true
	})
}

func (dm *deviceCacheManager) cleanupExpiredDevices() {
	now := time.Now()
	// With presence disabled there is no session to protect and the legacy one
	// hour timeout applies, even if sessions linger from a previous config.
	occupied := dm.hasSessions
	if !getAccessConfig().Presence.Enabled {
		occupied = nil
	}
	dm.cache.Range(func(key, value any) bool {
		cacheKey := key.(string)
		item := value.(*deviceCacheItem)
		if !item.expired(now) {
			return true
		}
		// The 8 hour fallback must not close the port of a device that is still
		// occupied: GET /connect has to keep returning the same endpoint until
		// the presence session ends.
		if occupied != nil && occupied(item.deviceID) {
			item.touch(now)
			return true
		}
		slog.Info("releasing expired device", "device_id", item.deviceID)
		if dm.cache.CompareAndDelete(cacheKey, item) {
			item.device.ReleaseDeviceConnect()
		}
		return true
	})
}

// deviceCacheTimeout returns the fallback device cache lifetime. With presence
// enabled actual release is driven by occupancy, so the cache only needs a long
// safety net; otherwise the legacy one hour applies.
func deviceCacheTimeout() time.Duration {
	if getAccessConfig().Presence.Enabled {
		return 8 * time.Hour
	}
	return time.Hour
}

var deviceManagerInstance = NewDeviceCacheManager()

func init() {
	deviceManagerInstance.hasSessions = func(deviceID string) bool {
		return presenceManagerInstance.HasSessions(deviceID)
	}
	go func() {
		ticker := time.NewTicker(1 * time.Second)
		defer ticker.Stop()
		for range ticker.C {
			deviceManagerInstance.cleanupExpiredDevices()
		}
	}()
}
