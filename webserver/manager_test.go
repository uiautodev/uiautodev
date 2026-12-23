package webserver

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"github.com/uiautodev/uiautodev/webserver/device"
)

// releaseCountingDevice records how often the cache closed the forwarding port.
type releaseCountingDevice struct {
	*device.DemoDevice
	releases int
}

func (d *releaseCountingDevice) ReleaseDeviceConnect() (bool, error) {
	d.releases++
	return true, nil
}

// remoteReleaseDevice marks the proxy endpoint; its ReleaseDeviceConnect would
// release the whole slave device, so per-owner cleanup must not call it.
type remoteReleaseDevice struct {
	*device.DemoDevice
	releases int
}

func (d *remoteReleaseDevice) IsRemoteDevice() bool { return true }

func (d *remoteReleaseDevice) ReleaseDeviceConnect() (bool, error) {
	d.releases++
	return true, nil
}

func newTestCacheItem(t *testing.T, deviceID, owner string, deadline time.Time) (*deviceCacheItem, *releaseCountingDevice) {
	t.Helper()
	fake := &releaseCountingDevice{DemoDevice: device.NewDemoDevice(deviceID)}
	return &deviceCacheItem{
		device:   &device.DeviceWrapper{Device: fake},
		deadline: deadline,
		timeout:  time.Hour,
		deviceID: deviceID,
		owner:    owner,
	}, fake
}

func TestReleaseReasonValid(t *testing.T) {
	valid := []releaseReason{
		releaseReasonOwnerEvicted,
		releaseReasonDeviceReleased,
		releaseReasonOwnerReleased,
		releaseReasonCacheExpired,
	}
	for _, reason := range valid {
		if !reason.Valid() {
			t.Errorf("%q should be a valid release reason", reason)
		}
	}
	if releaseReason("unknown").Valid() {
		t.Errorf("unknown release reason must not be valid")
	}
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
	oldItem, oldDevice := newTestCacheItem(t, "d-test", "alice", time.Now().Add(time.Hour))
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
	aliceItem, aliceDevice := newTestCacheItem(t, "d-test", "alice", time.Now().Add(time.Hour))
	bobItem, bobDevice := newTestCacheItem(t, "d-test", "bob", time.Now().Add(time.Hour))
	dm.cache.Store(deviceCacheKey("d-test", "alice"), aliceItem)
	dm.cache.Store(deviceCacheKey("d-test", "bob"), bobItem)

	dm.ReleaseDevice("d-test")

	if aliceDevice.releases != 1 || bobDevice.releases != 1 {
		t.Fatalf("expected both ports closed, got alice=%d bob=%d", aliceDevice.releases, bobDevice.releases)
	}
}

func TestDeviceCacheReleaseOwnerClosesOnlyThatIdentity(t *testing.T) {
	dm := NewDeviceCacheManager()
	aliceItem, aliceDevice := newTestCacheItem(t, "d-test", "alice", time.Now().Add(time.Hour))
	bobItem, bobDevice := newTestCacheItem(t, "d-test", "bob", time.Now().Add(time.Hour))
	dm.cache.Store(deviceCacheKey("d-test", "alice"), aliceItem)
	dm.cache.Store(deviceCacheKey("d-test", "bob"), bobItem)

	dm.ReleaseOwner("d-test", "alice")

	if aliceDevice.releases != 1 {
		t.Fatalf("alice's port must close, got %d releases", aliceDevice.releases)
	}
	if bobDevice.releases != 0 {
		t.Fatalf("bob's port must stay open, got %d releases", bobDevice.releases)
	}
	if _, ok := dm.cache.Load(deviceCacheKey("d-test", "alice")); ok {
		t.Fatalf("alice's cache entry should be gone")
	}
	if _, ok := dm.cache.Load(deviceCacheKey("d-test", "bob")); !ok {
		t.Fatalf("bob's cache entry must survive")
	}
}

func newRemoteTestCacheItem(t *testing.T, deviceID, owner string, deadline time.Time) (*deviceCacheItem, *remoteReleaseDevice) {
	t.Helper()
	remote := &remoteReleaseDevice{DemoDevice: device.NewDemoDevice(deviceID)}
	return &deviceCacheItem{
		device:   &device.DeviceWrapper{Device: remote},
		deadline: deadline,
		timeout:  time.Hour,
		deviceID: deviceID,
		owner:    owner,
	}, remote
}

func TestDeviceCacheReleaseOwnerSkipsRemoteDevice(t *testing.T) {
	dm := NewDeviceCacheManager()
	key := deviceCacheKey("r-test", "alice")
	item, remote := newRemoteTestCacheItem(t, "r-test", "alice", time.Now().Add(time.Hour))
	dm.cache.Store(key, item)

	dm.ReleaseOwner("r-test", "alice")

	if remote.releases != 0 {
		t.Fatalf("remote whole-device release must not run, got %d", remote.releases)
	}
	if _, ok := dm.cache.Load(key); ok {
		t.Fatalf("local cache entry should be dropped")
	}
}

// TestDeviceCacheOwnerEvictionSkipsRemoteDevice covers another identity
// taking over the device: only the master-side entry is dropped, the slave's
// whole-device DELETE /connect must stay reserved for ReleaseDevice.
func TestDeviceCacheOwnerEvictionSkipsRemoteDevice(t *testing.T) {
	dm := NewDeviceCacheManager()
	key := deviceCacheKey("r-test", "alice")
	item, remote := newRemoteTestCacheItem(t, "r-test", "alice", time.Now().Add(time.Hour))
	dm.cache.Store(key, item)

	dm.releaseOwnersLocked("r-test", deviceCacheKey("r-test", "bob"), releaseReasonOwnerEvicted)

	if remote.releases != 0 {
		t.Fatalf("remote whole-device release must not run on owner eviction, got %d", remote.releases)
	}
	if _, ok := dm.cache.Load(key); ok {
		t.Fatalf("evicted owner's cache entry should be dropped")
	}
}

// TestDeviceCacheCleanupSkipsRemoteDevice covers the timeout sweep: an expired
// single-owner entry is dropped locally without releasing the slave device.
func TestDeviceCacheCleanupSkipsRemoteDevice(t *testing.T) {
	useTempConfig(t)
	dm := NewDeviceCacheManager()
	dm.hasSessions = func(string, string) bool { return false }
	key := deviceCacheKey("r-test", "alice")
	item, remote := newRemoteTestCacheItem(t, "r-test", "alice", time.Now().Add(-time.Minute))
	dm.cache.Store(key, item)

	dm.cleanupExpiredDevices()

	if remote.releases != 0 {
		t.Fatalf("remote whole-device release must not run on cache expiry, got %d", remote.releases)
	}
	if _, ok := dm.cache.Load(key); ok {
		t.Fatalf("expired cache entry should be dropped")
	}
}

// TestDeviceCacheReleaseDeviceReleasesRemoteDevice locks the one path that must
// still reach the slave: an explicit whole-device release.
func TestDeviceCacheReleaseDeviceReleasesRemoteDevice(t *testing.T) {
	dm := NewDeviceCacheManager()
	key := deviceCacheKey("r-test", "alice")
	item, remote := newRemoteTestCacheItem(t, "r-test", "alice", time.Now().Add(time.Hour))
	dm.cache.Store(key, item)

	dm.ReleaseDevice("r-test")

	if remote.releases != 1 {
		t.Fatalf("whole-device release must call the slave, got %d", remote.releases)
	}
	if _, ok := dm.cache.Load(key); ok {
		t.Fatalf("released cache entry should be dropped")
	}
}

func TestDeviceCacheDropsDeviceLockEntries(t *testing.T) {
	dm := NewDeviceCacheManager()

	if _, err := dm.GetDevice("x-not-a-device", "alice", time.Hour); err == nil {
		t.Fatalf("expected an invalid device ID to fail")
	}
	if _, err := dm.GetDevice("d-test", "alice", time.Hour); err != nil {
		t.Fatalf("GetDevice failed: %v", err)
	}

	dm.deviceLocksMu.Lock()
	entries := len(dm.deviceLocks)
	dm.deviceLocksMu.Unlock()
	if entries != 0 {
		t.Fatalf("device locks must be dropped after use, got %d entries", entries)
	}
}

func TestDeviceCacheCleanupKeepsOccupiedPort(t *testing.T) {
	useTempConfig(t)
	dm := NewDeviceCacheManager()
	dm.hasSessions = func(deviceID, owner string) bool {
		return deviceID == "d-test" && owner == "alice"
	}
	key := deviceCacheKey("d-test", "alice")
	item, fake := newTestCacheItem(t, "d-test", "alice", time.Now().Add(-time.Minute))
	dm.cache.Store(key, item)

	dm.cleanupExpiredDevices()

	if fake.releases != 0 {
		t.Fatalf("occupied identity must keep its port, got %d releases", fake.releases)
	}
	if item.expired(time.Now()) {
		t.Fatalf("occupied cache entry should have been renewed")
	}
	if _, ok := dm.cache.Load(key); !ok {
		t.Fatalf("occupied cache entry must survive the cleanup")
	}
}

// TestDeviceCacheCleanupDoesNotRenewOtherIdentity reproduces a released user
// whose device is still observed by someone else: the observer's session must
// not keep the released user's forwarding port alive.
func TestDeviceCacheCleanupDoesNotRenewOtherIdentity(t *testing.T) {
	useTempConfig(t)
	dm := NewDeviceCacheManager()
	dm.hasSessions = func(deviceID, owner string) bool {
		return deviceID == "d-test" && owner == "bob"
	}
	key := deviceCacheKey("d-test", "alice")
	item, fake := newTestCacheItem(t, "d-test", "alice", time.Now().Add(-time.Minute))
	dm.cache.Store(key, item)

	dm.cleanupExpiredDevices()

	if fake.releases != 1 {
		t.Fatalf("released identity's port must close, got %d releases", fake.releases)
	}
	if _, ok := dm.cache.Load(key); ok {
		t.Fatalf("released identity's cache entry should be gone")
	}
}

func TestDeviceCacheCleanupReleasesUnoccupiedPort(t *testing.T) {
	useTempConfig(t)
	dm := NewDeviceCacheManager()
	dm.hasSessions = func(string, string) bool { return false }
	key := deviceCacheKey("d-test", "alice")
	item, fake := newTestCacheItem(t, "d-test", "alice", time.Now().Add(-time.Minute))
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
	aliceItem, aliceDevice := newTestCacheItem(t, "d-test", "anon:alice", time.Now().Add(time.Hour))
	bobItem, bobDevice := newTestCacheItem(t, "d-test", "anon:bob", time.Now().Add(time.Hour))
	dm.cache.Store(deviceCacheKey("d-test", "anon:alice"), aliceItem)
	dm.cache.Store(deviceCacheKey("d-test", "anon:bob"), bobItem)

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

// stubConnectDevice serves a stable endpoint so the connect handler can be
// exercised without a real Android device.
type stubConnectDevice struct {
	device.Device
	port     int
	released bool
}

func (d *stubConnectDevice) AcquireDeviceConnect() (*device.DeviceConnectInfo, error) {
	return &device.DeviceConnectInfo{
		Type:      "tcp",
		Transport: "adb",
		Endpoint:  fmt.Sprintf("localhost:%d", d.port),
	}, nil
}

func (d *stubConnectDevice) ReleaseDeviceConnect() (bool, error) {
	d.released = true
	return true, nil
}

// TestDeviceConnectEndpointPerIdentity locks the HTTP contract of GET /connect:
// the same bearer token keeps its endpoint, a different token gets a new one and
// the previous forwarding port is closed.
func TestDeviceConnectEndpointPerIdentity(t *testing.T) {
	useTempConfig(t)
	useSyntheticDevices(t)
	const deviceID = "d-connect-test"
	deviceManagerInstance.ReleaseDevice(deviceID)

	e := CreateEchoServerWithConfig(ServerConfig{DisableDeviceListing: true})

	var devices []*stubConnectDevice
	nextPort := 42000
	device.RegisterRemoteDeviceResolver(func(id string) (device.Device, bool) {
		if id != deviceID {
			return nil, false
		}
		d := &stubConnectDevice{port: nextPort}
		nextPort++
		devices = append(devices, d)
		return d, true
	})
	t.Cleanup(func() {
		device.RegisterRemoteDeviceResolver(nil)
		presenceManagerInstance.ReleaseDevice(deviceID)
		deviceManagerInstance.ReleaseDevice(deviceID)
	})

	connect := func(token string) (string, string) {
		t.Helper()
		req := httptest.NewRequest(http.MethodGet, "/api/v1/devices/"+deviceID+"/connect", nil)
		req.Header.Set("Authorization", "Bearer "+token)
		req.AddCookie(nicknameCookie("connect-test"))
		sessionID := attachTestSession(t, e, deviceID, req, "control")
		rec := httptest.NewRecorder()
		e.ServeHTTP(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("GET connect failed: %d %s", rec.Code, rec.Body.String())
		}
		var body struct {
			Data device.DeviceConnectInfo `json:"data"`
		}
		if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
			t.Fatalf("decode connect response: %v", err)
		}
		return body.Data.Endpoint, sessionID
	}

	aliceFirst, aliceSession := connect("token-alice")
	aliceAgain, _ := connect("token-alice")
	if aliceFirst != aliceAgain {
		t.Fatalf("same token must keep its endpoint, got %q then %q", aliceFirst, aliceAgain)
	}
	if len(devices) != 1 {
		t.Fatalf("same token must reuse the cached device, created %d", len(devices))
	}

	// While alice still occupies the device, bob cannot acquire a control
	// session and must not close or create alice's device.
	bobAcquire := httptest.NewRequest(http.MethodPut, "/api/v1/devices/"+deviceID+"/presence", strings.NewReader(`{"mode":"control"}`))
	bobAcquire.Header.Set("Content-Type", "application/json")
	bobAcquire.Header.Set("Authorization", "Bearer token-bob")
	bobAcquire.AddCookie(nicknameCookie("connect-test"))
	bobRec := httptest.NewRecorder()
	e.ServeHTTP(bobRec, bobAcquire)
	if bobRec.Code != http.StatusLocked {
		t.Fatalf("bob must be rejected with 423 while alice occupies the device, got %d %s", bobRec.Code, bobRec.Body.String())
	}
	if devices[0].released {
		t.Fatalf("a rejected acquire must not close the occupant's port")
	}
	if len(devices) != 1 {
		t.Fatalf("a rejected acquire must not create a device, got %d", len(devices))
	}

	// Releasing presence leaves the port in the 10s grace period. A different
	// identity must not reuse it.
	releaseReq := httptest.NewRequest(http.MethodDelete, "/api/v1/devices/"+aliceSession+"/presence", nil)
	releaseReq.Header.Set("Authorization", "Bearer token-alice")
	releaseRec := httptest.NewRecorder()
	e.ServeHTTP(releaseRec, releaseReq)
	require.Equal(t, http.StatusOK, releaseRec.Code, releaseRec.Body.String())
	bobEndpoint, _ := connect("token-bob")
	if bobEndpoint == aliceFirst {
		t.Fatalf("a different token must get a new endpoint, both %q", bobEndpoint)
	}
	if len(devices) != 2 {
		t.Fatalf("a different token must create a new device, got %d", len(devices))
	}
	if !devices[0].released {
		t.Fatalf("the previous identity's forwarding port must be closed")
	}
}
