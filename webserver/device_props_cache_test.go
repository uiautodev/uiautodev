package webserver

import (
	"errors"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	"github.com/labstack/echo/v4"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/uiautodev/uiautodev/webserver/device"
)

func TestDevicePropsTTL(t *testing.T) {
	assert.Equal(t, 7*24*time.Hour, devicePropsTTL("R5CT12345"))
	assert.Equal(t, 5*time.Minute, devicePropsTTL("emulator-5554"))
	assert.Equal(t, 5*time.Minute, devicePropsTTL("192.168.1.5:5555"))
}

func TestDevicePropsCacheLoadsAsync(t *testing.T) {
	release := make(chan struct{})
	started := make(chan string, 1)
	cache := newDevicePropsCache(func(id string) (map[string]any, error) {
		started <- id
		<-release
		return map[string]any{"serial": "one", "model": "Pixel", "product": "redfin"}, nil
	}, func(string) {})

	props := map[string]any{"serial": "one"}
	assert.True(t, cache.merge(props, "a-one", "one"))
	assert.NotContains(t, props, "model")
	require.Equal(t, "a-one", <-started)

	// The read is still in flight, so the device keeps reporting as loading.
	assert.True(t, cache.merge(map[string]any{"serial": "one"}, "a-one", "one"))

	close(release)
	require.Eventually(t, func() bool {
		merged := map[string]any{"serial": "one"}
		pending := cache.merge(merged, "a-one", "one")
		return !pending && merged["model"] == "Pixel" && merged["product"] == "redfin"
	}, time.Second, 10*time.Millisecond)
}

func TestDevicePropsCacheNotifiesOnlyWhenPropsChange(t *testing.T) {
	var calls atomic.Int32
	notified := make(chan struct{}, 4)
	cache := newDevicePropsCache(func(string) (map[string]any, error) {
		calls.Add(1)
		return map[string]any{"serial": "one", "model": "Pixel"}, nil
	}, func(string) { notified <- struct{}{} })

	props := map[string]any{"serial": "one"}
	cache.merge(props, "a-one", "one")
	require.Eventually(t, func() bool {
		merged := map[string]any{"serial": "one"}
		cache.merge(merged, "a-one", "one")
		return merged["model"] == "Pixel"
	}, time.Second, 10*time.Millisecond)
	<-notified

	// Force expiry: the same props are read again but no update is pushed.
	cache.mu.Lock()
	cache.entries["a-one"].expiresAt = time.Now().Add(-time.Second)
	cache.mu.Unlock()
	require.Eventually(t, func() bool {
		cache.merge(map[string]any{"serial": "one"}, "a-one", "one")
		return calls.Load() == 2
	}, time.Second, 10*time.Millisecond)
	require.Eventually(t, func() bool {
		cache.mu.Lock()
		defer cache.mu.Unlock()
		return cache.entries["a-one"].expiresAt.After(time.Now())
	}, time.Second, 10*time.Millisecond)

	select {
	case <-notified:
		t.Fatal("unchanged props must not notify subscribers")
	default:
	}
}

func TestDevicePropsCacheRetriesAfterFailure(t *testing.T) {
	var fail atomic.Bool
	fail.Store(true)
	cache := newDevicePropsCache(func(string) (map[string]any, error) {
		if fail.Load() {
			return nil, errors.New("adb unavailable")
		}
		return map[string]any{"serial": "one", "model": "Pixel"}, nil
	}, func(string) {})

	// A failed first read leaves the device not-loading with a retry window.
	assert.True(t, cache.merge(map[string]any{}, "a-one", "one"))
	require.Eventually(t, func() bool {
		cache.mu.Lock()
		defer cache.mu.Unlock()
		entry := cache.entries["a-one"]
		return entry != nil && !entry.hasData && time.Until(entry.expiresAt) > 20*time.Second
	}, time.Second, 10*time.Millisecond)
	assert.False(t, cache.merge(map[string]any{}, "a-one", "one"))

	cache.mu.Lock()
	cache.entries["a-one"].expiresAt = time.Now().Add(-time.Second)
	cache.mu.Unlock()
	fail.Store(false)
	require.Eventually(t, func() bool {
		merged := map[string]any{}
		cache.merge(merged, "a-one", "one")
		return merged["model"] == "Pixel"
	}, time.Second, 10*time.Millisecond)
}

func TestDevicePropsCacheKeepsStalePropsOnFailure(t *testing.T) {
	var fail atomic.Bool
	cache := newDevicePropsCache(func(string) (map[string]any, error) {
		if fail.Load() {
			return nil, errors.New("adb unavailable")
		}
		return map[string]any{"serial": "one", "model": "Pixel"}, nil
	}, func(string) {})

	cache.merge(map[string]any{}, "a-one", "one")
	require.Eventually(t, func() bool {
		merged := map[string]any{}
		cache.merge(merged, "a-one", "one")
		return merged["model"] == "Pixel"
	}, time.Second, 10*time.Millisecond)

	fail.Store(true)
	cache.mu.Lock()
	cache.entries["a-one"].expiresAt = time.Now().Add(-time.Second)
	cache.mu.Unlock()
	require.Eventually(t, func() bool {
		cache.merge(map[string]any{}, "a-one", "one")
		cache.mu.Lock()
		defer cache.mu.Unlock()
		entry := cache.entries["a-one"]
		return entry.hasData && time.Until(entry.expiresAt) > 20*time.Second
	}, time.Second, 10*time.Millisecond)

	// The stale props are still served while the retry is pending.
	merged := map[string]any{}
	assert.False(t, cache.merge(merged, "a-one", "one"))
	assert.Equal(t, "Pixel", merged["model"])
}

func TestBuildDeviceListFillsPropsAsync(t *testing.T) {
	deviceListPropsCache.reset()
	t.Cleanup(deviceListPropsCache.reset)

	e := echo.New()
	c := e.NewContext(httptest.NewRequest(http.MethodGet, "/", nil), httptest.NewRecorder())

	first, err := buildDeviceList(c, "demo", device.Demo)
	require.NoError(t, err)
	require.Len(t, first, 1)
	assert.Equal(t, "d-demo", first[0].ID)
	assert.True(t, first[0].PropsLoading)
	assert.Equal(t, "demo", first[0].Props["serial"])
	assert.NotContains(t, first[0].Props, "model")

	require.Eventually(t, func() bool {
		next, err := buildDeviceList(c, "demo", device.Demo)
		return err == nil && len(next) == 1 && !next[0].PropsLoading &&
			next[0].Props["model"] == "Demo Phone" && next[0].Props["product"] == "demo"
	}, 2*time.Second, 10*time.Millisecond)
}
