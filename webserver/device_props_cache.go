package webserver

import (
	"fmt"
	"log/slog"
	"reflect"
	"strings"
	"sync"
	"time"

	"github.com/uiautodev/uiautodev/webserver/device"
)

const (
	// devicePropsTTLPhysical is how long list props of a device with a stable
	// serial number stay cached. Model and product do not change while the same
	// hardware stays attached, so a long TTL keeps the list fast.
	devicePropsTTLPhysical = 7 * 24 * time.Hour
	// devicePropsTTLEphemeral covers emulators and network devices: their
	// serial (emulator-5554, host:port, ...) can be reused by another device, so
	// the cached props must expire much sooner.
	devicePropsTTLEphemeral = 5 * time.Minute
	// devicePropsRetryDelay is how long a failed props read is remembered before
	// the next attempt, so a broken device is not probed on every list refresh.
	devicePropsRetryDelay = 30 * time.Second
)

// devicePropsEntry is one cached props read for a device.
type devicePropsEntry struct {
	props     map[string]any
	hasData   bool
	expiresAt time.Time
}

// devicePropsCache keeps the slow Device.Info() props of local devices so a
// device list can answer immediately with the serial and fill in model/product
// in the background. The cache is safe for concurrent use.
type devicePropsCache struct {
	fetch  func(deviceID string) (map[string]any, error)
	notify func(deviceID string)

	mu       sync.Mutex
	entries  map[string]*devicePropsEntry
	inflight map[string]bool
}

func newDevicePropsCache(fetch func(string) (map[string]any, error), notify func(string)) *devicePropsCache {
	return &devicePropsCache{
		fetch:    fetch,
		notify:   notify,
		entries:  make(map[string]*devicePropsEntry),
		inflight: make(map[string]bool),
	}
}

// merge copies the cached props of deviceID into props and starts a background
// refresh when the cached copy is missing or expired. It reports whether the
// first read is still pending so the API can mark the props as loading.
func (c *devicePropsCache) merge(props map[string]any, deviceID, serial string) (pending bool) {
	now := time.Now()
	c.mu.Lock()
	entry := c.entries[deviceID]
	if entry != nil && entry.hasData {
		for key, value := range entry.props {
			if key == "serial" {
				continue
			}
			props[key] = value
		}
	}
	start := (entry == nil || !now.Before(entry.expiresAt)) && !c.inflight[deviceID]
	if start {
		c.inflight[deviceID] = true
	}
	pending = c.inflight[deviceID] && (entry == nil || !entry.hasData)
	c.mu.Unlock()

	if start {
		go c.refresh(deviceID, serial)
	}
	return pending
}

// refresh reads one device in the background and stores the result. A failed
// read keeps the last known props and only schedules a retry, so a transient
// adb/hdc error does not clear the list.
func (c *devicePropsCache) refresh(deviceID, serial string) {
	props, err := c.fetch(deviceID)

	c.mu.Lock()
	delete(c.inflight, deviceID)
	previous := c.entries[deviceID]
	if err != nil || len(props) == 0 {
		entry := previous
		if entry == nil {
			entry = &devicePropsEntry{}
			c.entries[deviceID] = entry
		}
		entry.expiresAt = time.Now().Add(devicePropsRetryDelay)
		c.mu.Unlock()
		if err != nil {
			slog.Debug("device props refresh failed", "device", deviceID, "error", err)
		}
		return
	}
	changed := previous == nil || !previous.hasData || !reflect.DeepEqual(previous.props, props)
	c.entries[deviceID] = &devicePropsEntry{
		props:     props,
		hasData:   true,
		expiresAt: time.Now().Add(devicePropsTTL(serial)),
	}
	c.mu.Unlock()

	if changed {
		c.notify(deviceID)
	}
}

// reset drops every cached entry. It exists for tests that need an empty cache.
func (c *devicePropsCache) reset() {
	c.mu.Lock()
	c.entries = make(map[string]*devicePropsEntry)
	c.inflight = make(map[string]bool)
	c.mu.Unlock()
}

// devicePropsTTL picks the cache duration from the serial shape: emulator and
// network serials are reused, everything else identifies the hardware.
func devicePropsTTL(serial string) time.Duration {
	if strings.HasPrefix(serial, "emulator-") || strings.Contains(serial, ":") {
		return devicePropsTTLEphemeral
	}
	return devicePropsTTLPhysical
}

// fetchDeviceListProps is the production props reader used by the cache.
func fetchDeviceListProps(deviceID string) (map[string]any, error) {
	dev, err := device.NewDevice(deviceID)
	if err != nil {
		return nil, err
	}
	info := dev.Info()
	if info.Props == nil {
		return nil, fmt.Errorf("device %s returned no props", deviceID)
	}
	return info.Props, nil
}

// deviceListPropsCache warms the list props of every local device. Local list
// streams are woken as soon as a refresh completes, and the cluster snapshot is
// invalidated so upstream masters receive the new props on their next poll.
var deviceListPropsCache = newDevicePropsCache(fetchDeviceListProps, func(deviceID string) {
	if info, err := device.ParseDeviceID(deviceID); err == nil {
		notifyDeviceChange(info.Type.String())
	}
	invalidateClusterSnapshotCache()
})

// localDeviceProps builds the props of a local device by merging the cached
// info and warming the cache. The bool reports whether the info is loading.
func localDeviceProps(deviceID, serial string) (map[string]any, bool) {
	props := map[string]any{"serial": serial}
	pending := deviceListPropsCache.merge(props, deviceID, serial)
	return props, pending
}
