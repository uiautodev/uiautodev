package webserver

import (
	"log/slog"
	"sync"
	"time"

	"github.com/uiautodev/uiautodev/webserver/device"
)

// releaseReason is the cache-level reason a forwarding port is closed. It is
// logged so a release can be matched with the acquire that opened the port.
type releaseReason string

const (
	releaseReasonOwnerEvicted   releaseReason = "owner evicted"
	releaseReasonDeviceReleased releaseReason = "device released"
	releaseReasonOwnerReleased  releaseReason = "owner released"
	releaseReasonCacheExpired   releaseReason = "cache expired"
)

// Valid reports whether r is one of the reasons the cache writes to its logs.
func (r releaseReason) Valid() bool {
	switch r {
	case releaseReasonOwnerEvicted, releaseReasonDeviceReleased,
		releaseReasonOwnerReleased, releaseReasonCacheExpired:
		return true
	}
	return false
}

// deviceCacheItem is one cached device plus its release deadline. The mutex
// guards every field so the cleanup goroutine and request handlers do not race.
type deviceCacheItem struct {
	mu       sync.Mutex
	device   *device.DeviceWrapper
	deadline time.Time
	timeout  time.Duration
	deviceID string
	// owner is the identity the forwarding port belongs to. Cleanup uses it to
	// renew only the entry of an identity that still holds a presence session,
	// so a released identity's tunnel is not kept alive by someone else.
	owner string
	// endpoint is the last forwarding endpoint handed out by AcquireConnect. It
	// is only used by the release log, so a release can carry the same port as
	// its acquire even though the device has already closed it.
	endpoint string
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

func (item *deviceCacheItem) setEndpoint(endpoint string) {
	item.mu.Lock()
	item.endpoint = endpoint
	item.mu.Unlock()
}

func (item *deviceCacheItem) currentEndpoint() string {
	item.mu.Lock()
	defer item.mu.Unlock()
	return item.endpoint
}

// deviceLock is a reference-counted per-device mutex. The cache manager drops
// the map entry once the last caller leaves so random device IDs from failed
// /connect requests cannot grow the lock table without bound.
type deviceLock struct {
	mu   sync.Mutex
	refs int
}

type deviceCacheManager struct {
	cache sync.Map
	// deviceLocks serializes connect acquisition with cache release per device.
	// Another identity may close the port from the request path, and that must
	// not overlap the acquire the current user is performing.
	deviceLocksMu sync.Mutex
	deviceLocks   map[string]*deviceLock
	// hasSessions reports whether an identity still holds a presence session on
	// the device. A nil hook means "not occupied"; tests replace it with a fake.
	hasSessions func(deviceID, identityID string) bool
}

// NewDeviceCacheManager returns an empty cache. The process-wide instance wires
// the presence hook and starts its cleanup loop in init, once every package
// variable (including the presence manager) is initialized; tests get a
// manager without a goroutine.
func NewDeviceCacheManager() *deviceCacheManager {
	return &deviceCacheManager{deviceLocks: make(map[string]*deviceLock)}
}

// lockDevice serializes cache operations of one device and returns the unlock
// function. Creating a device can block (a network serial runs `adb connect`),
// so the lock is per device instead of process wide.
func (dm *deviceCacheManager) lockDevice(deviceID string) func() {
	dm.deviceLocksMu.Lock()
	if dm.deviceLocks == nil {
		dm.deviceLocks = make(map[string]*deviceLock)
	}
	entry := dm.deviceLocks[deviceID]
	if entry == nil {
		entry = &deviceLock{}
		dm.deviceLocks[deviceID] = entry
	}
	entry.refs++
	dm.deviceLocksMu.Unlock()

	entry.mu.Lock()
	return func() {
		entry.mu.Unlock()
		dm.deviceLocksMu.Lock()
		entry.refs--
		if entry.refs == 0 {
			delete(dm.deviceLocks, deviceID)
		}
		dm.deviceLocksMu.Unlock()
	}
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

// deviceLookupError marks a failure to create the device, as opposed to a
// failure to open its forwarding port, so the connect handler keeps its
// original 400/500 split.
type deviceLookupError struct{ err error }

func (e *deviceLookupError) Error() string { return e.err.Error() }
func (e *deviceLookupError) Unwrap() error { return e.err }

// AcquireConnect returns the forwarding endpoint of the device for the caller.
// The cache lookup and AcquireDeviceConnect run under the device lock, so a new
// identity can never close this port between the lookup and the acquire.
func (dm *deviceCacheManager) AcquireConnect(deviceId, owner string, timeout time.Duration) (*device.DeviceConnectInfo, error) {
	unlock := dm.lockDevice(deviceId)
	defer unlock()
	dev, err := dm.getDeviceLocked(deviceId, owner, timeout)
	if err != nil {
		return nil, &deviceLookupError{err: err}
	}
	info, err := dev.AcquireDeviceConnect()
	if err != nil {
		return nil, err
	}
	if actual, ok := dm.cache.Load(deviceCacheKey(deviceId, owner)); ok {
		actual.(*deviceCacheItem).setEndpoint(info.Endpoint)
	}
	return info, nil
}

// GetDevice returns the cached device without acquiring its forwarding port.
func (dm *deviceCacheManager) GetDevice(deviceId, owner string, timeout time.Duration) (*device.DeviceWrapper, error) {
	unlock := dm.lockDevice(deviceId)
	defer unlock()
	return dm.getDeviceLocked(deviceId, owner, timeout)
}

// getDeviceLocked implements the cache lookup and eviction. Caller holds the
// device lock.
func (dm *deviceCacheManager) getDeviceLocked(deviceId, owner string, timeout time.Duration) (*device.DeviceWrapper, error) {
	key := deviceCacheKey(deviceId, owner)
	if actual, ok := dm.cache.Load(key); ok {
		item := actual.(*deviceCacheItem)
		item.touch(time.Now())
		return item.device, nil
	}

	// Another identity still has this device cached: release its forwarding
	// port before opening a new one, so a new user never gets the previous
	// user's port.
	dm.releaseOwnersLocked(deviceId, key, releaseReasonOwnerEvicted)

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
		owner:    owner,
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
	unlock := dm.lockDevice(deviceId)
	defer unlock()
	dm.releaseOwnersLocked(deviceId, "", releaseReasonDeviceReleased)
}

// ReleaseOwner closes the forwarding port cached for one identity only. It is
// used when an identity leaves a device that another identity still observes:
// the device itself stays, but the released user's port must not wait for the
// eight hour fallback.
func (dm *deviceCacheManager) ReleaseOwner(deviceId, owner string) {
	unlock := dm.lockDevice(deviceId)
	defer unlock()
	key := deviceCacheKey(deviceId, owner)
	actual, ok := dm.cache.Load(key)
	if !ok {
		return
	}
	item := actual.(*deviceCacheItem)
	if dm.cache.CompareAndDelete(key, item) {
		dm.releaseConnect(item, releaseReasonOwnerReleased)
	}
}

// releaseConnect closes the forwarding port of one cache entry. Every release
// path funnels through here so the cache drop, the remote special case and the
// release log stay in one place.
func (dm *deviceCacheManager) releaseConnect(item *deviceCacheItem, reason releaseReason) {
	// A cluster proxy shares one slave endpoint between every user of the
	// remote device. Owner eviction, an explicit owner release and cache expiry
	// drop a single owner's entry, so calling the slave's DELETE /connect would
	// close the endpoint other users rely on. Only ReleaseDevice releases the
	// slave endpoint; the master-side entry is dropped either way.
	if remote, ok := item.device.Device.(device.RemoteDevice); ok && remote.IsRemoteDevice() && reason != releaseReasonDeviceReleased {
		slog.Info("dropping remote device cache entry", "device_id", item.deviceID, "owner", item.owner, "reason", reason)
		return
	}
	released, err := item.device.ReleaseDeviceConnect()
	if err != nil {
		slog.Warn("failed to release device", "device_id", item.deviceID, "owner", item.owner, "endpoint", item.currentEndpoint(), "reason", reason, "error", err)
		return
	}
	if released {
		slog.Info("released device connection", "device_id", item.deviceID, "owner", item.owner, "endpoint", item.currentEndpoint(), "reason", reason)
	}
}

// releaseOwnersLocked closes every cached forwarding port of a device except
// the one stored under keepKey (empty means all of them). Caller holds the
// device lock.
func (dm *deviceCacheManager) releaseOwnersLocked(deviceId, keepKey string, reason releaseReason) {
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
			dm.releaseConnect(item, reason)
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
		unlock := dm.lockDevice(item.deviceID)
		defer unlock()
		// A request may have touched the entry while this sweep waited for the
		// device lock; do not close a port that was just re-acquired.
		if !item.expired(now) {
			return true
		}
		// The 8 hour fallback must not close the port of a device that is still
		// occupied by this identity: GET /connect has to keep returning the same
		// endpoint until that presence session ends. Renewing by device would
		// keep a released user's tunnel alive just because someone else observes
		// the device.
		if occupied != nil && occupied(item.deviceID, item.owner) {
			item.touch(now)
			return true
		}
		if dm.cache.CompareAndDelete(cacheKey, item) {
			dm.releaseConnect(item, releaseReasonCacheExpired)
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
	deviceManagerInstance.hasSessions = func(deviceID, identityID string) bool {
		return presenceManagerInstance.HasSessions(deviceID, identityID)
	}
	go func() {
		ticker := time.NewTicker(1 * time.Second)
		defer ticker.Stop()
		for range ticker.C {
			deviceManagerInstance.cleanupExpiredDevices()
		}
	}()
}
