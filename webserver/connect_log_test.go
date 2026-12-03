package webserver

import (
	"bytes"
	"encoding/json"
	"errors"
	"log/slog"
	"strings"
	"testing"
	"time"

	"github.com/uiautodev/uiautodev/webserver/device"
)

type failingConnectLogDevice struct {
	*device.DemoDevice
}

func (d *failingConnectLogDevice) ReleaseDeviceConnect() error {
	return errors.New("close failed")
}

func captureConnectLogs(t *testing.T) *bytes.Buffer {
	t.Helper()
	var output bytes.Buffer
	previous := slog.Default()
	slog.SetDefault(slog.New(slog.NewJSONHandler(&output, nil)))
	t.Cleanup(func() { slog.SetDefault(previous) })
	return &output
}

func lastConnectLog(t *testing.T, output *bytes.Buffer) map[string]any {
	t.Helper()
	lines := strings.Split(strings.TrimSpace(output.String()), "\n")
	var entry map[string]any
	if err := json.Unmarshal([]byte(lines[len(lines)-1]), &entry); err != nil {
		t.Fatalf("invalid log: %v: %s", err, output.String())
	}
	return entry
}

func TestConnectAcquisitionLogs(t *testing.T) {
	output := captureConnectLogs(t)
	dm := NewDeviceCacheManager()
	fake := &stubConnectDevice{port: 12345}
	dm.cache.Store(deviceCacheKey("d-test", "alice"), &deviceCacheItem{
		device: &device.DeviceWrapper{Device: fake}, deviceID: "d-test", owner: "alice", timeout: time.Hour,
	})
	info, err := dm.AcquireConnect("d-test", "alice", time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	entry := lastConnectLog(t, output)
	if entry["msg"] != "adb connect acquired" || entry["endpoint"] != info.Endpoint || entry["owner"] != "alice" || entry["device_id"] != "d-test" {
		t.Fatalf("unexpected acquisition log: %v", entry)
	}

	for _, id := range []string{"invalid", "d-unsupported"} {
		output.Reset()
		if _, err := dm.AcquireConnect(id, "alice", time.Hour); err == nil {
			t.Fatal("expected acquisition failure")
		}
		entry = lastConnectLog(t, output)
		if entry["msg"] != "adb connect acquire failed" || entry["level"] != "WARN" || entry["error"] == nil {
			t.Fatalf("unexpected failure log: %v", entry)
		}
	}
}

func TestConnectReleaseLogs(t *testing.T) {
	for _, reason := range []connectReleaseReason{connectReleaseDevice, connectReleaseOwner, connectReleaseOwnerChanged, connectReleaseExpired} {
		t.Run(string(reason), func(t *testing.T) {
			output := captureConnectLogs(t)
			item, fake := newTestCacheItem(t, "d-test", "alice", time.Now())
			releaseConnect(item, reason)
			entry := lastConnectLog(t, output)
			if !reason.Valid() || fake.releases != 1 || entry["msg"] != "adb connect released" || entry["reason"] != string(reason) || entry["owner"] != "alice" || entry["device_id"] != "d-test" {
				t.Fatalf("unexpected release log: %v", entry)
			}
		})
	}
}

func TestConnectReleaseFailureLog(t *testing.T) {
	output := captureConnectLogs(t)
	releaseConnect(&deviceCacheItem{
		device: &device.DeviceWrapper{Device: &failingConnectLogDevice{}}, deviceID: "d-test", owner: "alice",
	}, connectReleaseDevice)
	entry := lastConnectLog(t, output)
	if entry["msg"] != "adb connect release failed" || entry["level"] != "WARN" || entry["error"] != "close failed" {
		t.Fatalf("unexpected failure log: %v", entry)
	}
}

func TestRemoteOwnerEvictionLog(t *testing.T) {
	output := captureConnectLogs(t)
	fake := &remoteReleaseDevice{}
	releaseConnect(&deviceCacheItem{
		device: &device.DeviceWrapper{Device: fake}, deviceID: "r-test", owner: "alice",
	}, connectReleaseOwner)
	entry := lastConnectLog(t, output)
	if fake.releases != 0 || entry["msg"] != "adb connect cache evicted" || entry["remote"] != true {
		t.Fatalf("unexpected remote eviction: %v", entry)
	}
	if connectReleaseReason("invalid").Valid() {
		t.Fatal("invalid release reason accepted")
	}
}
