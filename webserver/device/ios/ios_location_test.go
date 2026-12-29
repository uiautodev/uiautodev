package ios

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"sync"
	"testing"
	"time"

	goios "github.com/danielpaulus/go-ios/ios"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/uiautodev/uiautodev/webserver/device/internal/core"
	"github.com/uiautodev/uiautodev/webserver/device/ios/iosnative"
)

func TestFormatLocationPair(t *testing.T) {
	assert.Equal(t, "31.2304,121.4737", formatLocationPair(31.2304, 121.4737))
	assert.Equal(t, "-33.8688,151.2093", formatLocationPair(-33.8688, 151.2093))
}

func installFakeXcrun(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	logPath := filepath.Join(dir, "xcrun.log")
	script := "#!/bin/sh\nprintf '%s\\n' \"$@\" >> " + logPath + "\n"
	require.NoError(t, os.WriteFile(filepath.Join(dir, "xcrun"), []byte(script), 0755))
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
	return logPath
}

func TestSimulatorLocationCommands(t *testing.T) {
	if runtime.GOOS != "darwin" {
		t.Skip("simulator location commands are macOS only")
	}
	logPath := installFakeXcrun(t)

	udid := "AAAAAAAA-1111-2222-3333-444444444444"
	require.NoError(t, simulatorSetLocation(udid, core.DeviceLocation{Latitude: 31.2304, Longitude: 121.4737}))
	require.NoError(t, simulatorClearLocation(udid))

	data, err := os.ReadFile(logPath)
	require.NoError(t, err)
	assert.Equal(t, "simctl\nlocation\n"+udid+"\nset\n31.2304,121.4737\n"+
		"simctl\nlocation\n"+udid+"\nclear\n", string(data))
}

func TestIOSDeviceLocationDispatchSimulator(t *testing.T) {
	if runtime.GOOS != "darwin" {
		t.Skip("simulator location commands are macOS only")
	}
	logPath := installFakeXcrun(t)

	originalEnsure := ensureIOSWDAForLocation
	t.Cleanup(func() { ensureIOSWDAForLocation = originalEnsure })
	ensureCalls := 0
	ensureIOSWDAForLocation = func(*IOSDevice) error {
		ensureCalls++
		return errors.New("EnsureWDA must not run for simulators")
	}

	udid := "BBBBBBBB-1111-2222-3333-444444444444"
	device := &IOSDevice{udid: udid, simulator: true}
	require.NoError(t, device.SetLocation(core.DeviceLocation{Latitude: 31.2304, Longitude: 121.4737}))
	require.NoError(t, device.ClearLocation())
	assert.Equal(t, 0, ensureCalls)

	data, err := os.ReadFile(logPath)
	require.NoError(t, err)
	assert.Equal(t, "simctl\nlocation\n"+udid+"\nset\n31.2304,121.4737\n"+
		"simctl\nlocation\n"+udid+"\nclear\n", string(data))
}

type fakeLocationRSDProvider map[string]int

func (f fakeLocationRSDProvider) GetPort(service string) int { return f[service] }
func (f fakeLocationRSDProvider) GetService(port int) string {
	for service, p := range f {
		if p == port {
			return service
		}
	}
	return ""
}
func (f fakeLocationRSDProvider) GetServices() map[string]goios.RsdServiceEntry {
	out := map[string]goios.RsdServiceEntry{}
	for service, port := range f {
		out[service] = goios.RsdServiceEntry{Port: uint32(port)}
	}
	return out
}

type fakeIOSLocationService struct {
	lat, lon   float64
	startCalls int
	stopCalls  int
	closeCalls int
	startErr   error
	stopErr    error
}

func (f *fakeIOSLocationService) StartSimulateLocation(lat, lon float64) error {
	f.startCalls++
	if f.startErr != nil {
		return f.startErr
	}
	f.lat, f.lon = lat, lon
	return nil
}

func (f *fakeIOSLocationService) StopSimulateLocation() error {
	f.stopCalls++
	return f.stopErr
}

func (f *fakeIOSLocationService) Close() { f.closeCalls++ }

type recordingNativeControl struct {
	iosnative.NativeControl
	ensureCalls int
	setCalls    int
	clearCalls  int
	lat, lon    float64
}

func (f *recordingNativeControl) Ensure() error { f.ensureCalls++; return nil }
func (f *recordingNativeControl) SetLocation(location iosnative.DeviceLocation) error {
	f.setCalls++
	f.lat, f.lon = location.Latitude, location.Longitude
	return nil
}
func (f *recordingNativeControl) ClearLocation() error { f.clearCalls++; return nil }

func resetIOSLocationCachesForTest() {
	rsdLocationSessionsMu.Lock()
	rsdLocationSessions = map[string]*rsdLocationSession{}
	rsdLocationSessionsMu.Unlock()
	simLocationStatesMu.Lock()
	simLocationStates = map[string]*simLocationState{}
	simLocationStatesMu.Unlock()
}

func setPhysicalIOSVersionForTest(t *testing.T, udid, version string) {
	t.Helper()
	original := iosPhysicalInfoLookup
	iosPhysicalInfoLookup = func(got string) iosPhysicalInfo {
		if got != udid {
			t.Errorf("version lookup for %q, want %q", got, udid)
		}
		return iosPhysicalInfo{version: version}
	}
	resetIOSVersionCacheForTest()
	resetIOSLocationCachesForTest()
	t.Cleanup(func() {
		iosPhysicalInfoLookup = original
		resetIOSVersionCacheForTest()
		resetIOSLocationCachesForTest()
	})
}

func TestIOSPhysicalLocationRejectsAltitude(t *testing.T) {
	udid := "00008110-000A1C2E0A8880AA"
	for _, version := range []string{"16.7", "18.2", "27.3"} {
		t.Run(version, func(t *testing.T) {
			setPhysicalIOSVersionForTest(t, udid, version)
			called := 0
			origEnsureTunnel := ensureIOSLocationTunnel
			origGetRSD := getIOSRSDDevice
			origNewService := newIOSLocationService
			origGetLockdown := getIOSLockdownDevice
			origSetSim := setIOSSimLocation
			origEnsureWDA := ensureIOSWDAForLocation
			t.Cleanup(func() {
				ensureIOSLocationTunnel = origEnsureTunnel
				getIOSRSDDevice = origGetRSD
				newIOSLocationService = origNewService
				getIOSLockdownDevice = origGetLockdown
				setIOSSimLocation = origSetSim
				ensureIOSWDAForLocation = origEnsureWDA
			})
			ensureIOSLocationTunnel = func(string) error { called++; return errors.New("unexpected tunnel") }
			getIOSRSDDevice = func(string) (goios.DeviceEntry, error) {
				called++
				return goios.DeviceEntry{}, errors.New("unexpected rsd")
			}
			newIOSLocationService = func(goios.DeviceEntry) (iosLocationSimulationService, error) {
				called++
				return nil, errors.New("unexpected service")
			}
			getIOSLockdownDevice = func(string) (goios.DeviceEntry, error) {
				called++
				return goios.DeviceEntry{}, errors.New("unexpected lockdown")
			}
			setIOSSimLocation = func(goios.DeviceEntry, string, string) error {
				called++
				return errors.New("unexpected simlocation")
			}
			ensureIOSWDAForLocation = func(*IOSDevice) error {
				called++
				return errors.New("unexpected wda")
			}

			ctl := &recordingNativeControl{}
			device := &IOSDevice{udid: udid, nativeCtl: ctl}
			altitude := 12.5
			err := device.SetLocation(core.DeviceLocation{Latitude: 31.2304, Longitude: 121.4737, Altitude: &altitude})
			require.ErrorIs(t, err, core.ErrLocationAltitudeUnsupported)
			assert.Contains(t, err.Error(), "altitude")
			assert.Equal(t, 0, called)
			assert.Equal(t, 0, ctl.ensureCalls)
			assert.Equal(t, 0, ctl.setCalls)
		})
	}
}

func TestIOSPhysicalLocationDispatchRSDCachesSession(t *testing.T) {
	udid := "00008110-000A1C2E0A8880BB"
	setPhysicalIOSVersionForTest(t, udid, "18.2")
	origEnsureTunnel := ensureIOSLocationTunnel
	origGetRSD := getIOSRSDDevice
	origNewService := newIOSLocationService
	origGetLockdown := getIOSLockdownDevice
	origEnsureWDA := ensureIOSWDAForLocation
	t.Cleanup(func() {
		ensureIOSLocationTunnel = origEnsureTunnel
		getIOSRSDDevice = origGetRSD
		newIOSLocationService = origNewService
		getIOSLockdownDevice = origGetLockdown
		ensureIOSWDAForLocation = origEnsureWDA
	})

	tunnelCalls := 0
	ensureIOSLocationTunnel = func(got string) error {
		assert.Equal(t, udid, got)
		tunnelCalls++
		return nil
	}
	deviceLookups := 0
	getIOSRSDDevice = func(got string) (goios.DeviceEntry, error) {
		deviceLookups++
		return goios.DeviceEntry{
			Properties: goios.DeviceProperties{SerialNumber: got},
			Rsd:        fakeLocationRSDProvider{"com.apple.instruments.dtservicehub": 50001},
		}, nil
	}
	svc := &fakeIOSLocationService{}
	serviceCalls := 0
	newIOSLocationService = func(goios.DeviceEntry) (iosLocationSimulationService, error) {
		serviceCalls++
		return svc, nil
	}
	getIOSLockdownDevice = func(string) (goios.DeviceEntry, error) {
		t.Fatal("RSD device called lockdown simlocation")
		return goios.DeviceEntry{}, nil
	}
	ensureIOSWDAForLocation = func(*IOSDevice) error {
		t.Fatal("physical location must not touch WebDriverAgent")
		return nil
	}

	device := &IOSDevice{udid: udid}
	require.NoError(t, device.SetLocation(core.DeviceLocation{Latitude: 31.2304, Longitude: 121.4737}))
	require.NoError(t, device.SetLocation(core.DeviceLocation{Latitude: 1, Longitude: 2}))
	assert.Equal(t, 1, serviceCalls)
	assert.Equal(t, 1, tunnelCalls)
	assert.Equal(t, 1, deviceLookups)
	assert.Equal(t, 2, svc.startCalls)
	assert.InDelta(t, 1.0, svc.lat, 1e-9)
	assert.InDelta(t, 2.0, svc.lon, 1e-9)
	assert.NotSame(t, sharedRSDLocationSession(udid), sharedRSDLocationSession("other-udid"))

	require.NoError(t, device.ClearLocation())
	assert.Equal(t, 1, svc.stopCalls)
}

func TestRSDLocationRebuildsConnectionOnceOnSet(t *testing.T) {
	udid := "00008110-000A1C2E0A8880CC"
	setPhysicalIOSVersionForTest(t, udid, "18.2")
	origEnsureTunnel := ensureIOSLocationTunnel
	origGetRSD := getIOSRSDDevice
	origNewService := newIOSLocationService
	t.Cleanup(func() {
		ensureIOSLocationTunnel = origEnsureTunnel
		getIOSRSDDevice = origGetRSD
		newIOSLocationService = origNewService
	})
	ensureIOSLocationTunnel = func(string) error { return nil }
	getIOSRSDDevice = func(got string) (goios.DeviceEntry, error) {
		return goios.DeviceEntry{
			Properties: goios.DeviceProperties{SerialNumber: got},
			Rsd:        fakeLocationRSDProvider{},
		}, nil
	}

	broken := &fakeIOSLocationService{startErr: errors.New("dtx closed")}
	healthy := &fakeIOSLocationService{}
	queue := []*fakeIOSLocationService{broken, healthy}
	factoryCalls := 0
	newIOSLocationService = func(goios.DeviceEntry) (iosLocationSimulationService, error) {
		if factoryCalls >= len(queue) {
			t.Fatalf("unexpected service connection %d", factoryCalls)
		}
		svc := queue[factoryCalls]
		factoryCalls++
		return svc, nil
	}

	device := &IOSDevice{udid: udid}
	require.NoError(t, device.SetLocation(core.DeviceLocation{Latitude: 31.2304, Longitude: 121.4737}))
	assert.Equal(t, 2, factoryCalls)
	assert.Equal(t, 1, broken.closeCalls)
	assert.Equal(t, 1, healthy.startCalls)
	assert.InDelta(t, 31.2304, healthy.lat, 1e-9)
}

func TestRSDLocationClearFailureRetriesOnNextRequest(t *testing.T) {
	udid := "00008110-000A1C2E0A8880DD"
	setPhysicalIOSVersionForTest(t, udid, "18.2")
	origEnsureTunnel := ensureIOSLocationTunnel
	origGetRSD := getIOSRSDDevice
	origNewService := newIOSLocationService
	t.Cleanup(func() {
		ensureIOSLocationTunnel = origEnsureTunnel
		getIOSRSDDevice = origGetRSD
		newIOSLocationService = origNewService
	})
	ensureIOSLocationTunnel = func(string) error { return nil }
	getIOSRSDDevice = func(got string) (goios.DeviceEntry, error) {
		return goios.DeviceEntry{
			Properties: goios.DeviceProperties{SerialNumber: got},
			Rsd:        fakeLocationRSDProvider{},
		}, nil
	}

	active := &fakeIOSLocationService{stopErr: errors.New("offline")}
	failOne := &fakeIOSLocationService{stopErr: errors.New("offline")}
	recovered := &fakeIOSLocationService{}
	queue := []*fakeIOSLocationService{active, failOne, recovered}
	factoryCalls := 0
	newIOSLocationService = func(goios.DeviceEntry) (iosLocationSimulationService, error) {
		if factoryCalls >= len(queue) {
			t.Fatalf("unexpected service connection %d", factoryCalls)
		}
		svc := queue[factoryCalls]
		factoryCalls++
		return svc, nil
	}

	device := &IOSDevice{udid: udid}
	require.NoError(t, device.SetLocation(core.DeviceLocation{Latitude: 31.2304, Longitude: 121.4737}))
	require.Error(t, device.ClearLocation())
	assert.Equal(t, 2, factoryCalls)
	assert.Equal(t, 1, active.stopCalls)
	assert.Equal(t, 1, failOne.stopCalls)

	require.NoError(t, device.ClearLocation())
	assert.Equal(t, 3, factoryCalls)
	assert.Equal(t, 1, recovered.stopCalls)
}

func TestRSDLocationSessionSerializesPerUDID(t *testing.T) {
	udid := "00008110-000A1C2E0A8880EE"
	setPhysicalIOSVersionForTest(t, udid, "18.2")
	origEnsureTunnel := ensureIOSLocationTunnel
	origGetRSD := getIOSRSDDevice
	origNewService := newIOSLocationService
	t.Cleanup(func() {
		ensureIOSLocationTunnel = origEnsureTunnel
		getIOSRSDDevice = origGetRSD
		newIOSLocationService = origNewService
	})
	ensureIOSLocationTunnel = func(string) error { return nil }
	getIOSRSDDevice = func(got string) (goios.DeviceEntry, error) {
		return goios.DeviceEntry{
			Properties: goios.DeviceProperties{SerialNumber: got},
			Rsd:        fakeLocationRSDProvider{},
		}, nil
	}

	type blockingService = blockingLocationState
	svc := &blockingService{
		firstEntered: make(chan struct{}),
		releaseFirst: make(chan struct{}),
	}
	newIOSLocationService = func(goios.DeviceEntry) (iosLocationSimulationService, error) {
		return &blockingLocationService{blockingLocationState: svc}, nil
	}

	device := &IOSDevice{udid: udid}
	done := make(chan error, 1)
	go func() {
		done <- device.SetLocation(core.DeviceLocation{Latitude: 1, Longitude: 2})
	}()
	select {
	case <-svc.firstEntered:
	case <-time.After(time.Second):
		t.Fatal("first SetLocation never entered the session")
	}
	secondDone := make(chan error, 1)
	go func() {
		secondDone <- device.SetLocation(core.DeviceLocation{Latitude: 3, Longitude: 4})
	}()
	select {
	case err := <-secondDone:
		t.Fatalf("second SetLocation completed while first held the session: %v", err)
	case <-time.After(30 * time.Millisecond):
	}
	close(svc.releaseFirst)
	require.NoError(t, <-done)
	require.NoError(t, <-secondDone)

	svc.mu.Lock()
	defer svc.mu.Unlock()
	assert.Equal(t, 1, svc.maxActive)
	assert.Equal(t, 2, svc.calls)
}

type blockingLocationState struct {
	mu           sync.Mutex
	active       int
	maxActive    int
	calls        int
	firstEntered chan struct{}
	releaseFirst chan struct{}
}

type blockingLocationService struct {
	*blockingLocationState
	firstOnce sync.Once
}

func (s *blockingLocationService) StartSimulateLocation(lat, lon float64) error {
	s.mu.Lock()
	s.active++
	if s.active > s.maxActive {
		s.maxActive = s.active
	}
	first := false
	s.firstOnce.Do(func() { first = true })
	s.mu.Unlock()
	if first {
		close(s.firstEntered)
		<-s.releaseFirst
	}
	s.mu.Lock()
	s.calls++
	s.active--
	s.mu.Unlock()
	return nil
}
func (s *blockingLocationService) StopSimulateLocation() error { return nil }
func (s *blockingLocationService) Close()                      {}

func TestIOSPhysicalLocationDispatchLegacySimlocation(t *testing.T) {
	udid := "00008110-000A1C2E0A8880FF"
	setPhysicalIOSVersionForTest(t, udid, "16.7")
	origGetLockdown := getIOSLockdownDevice
	origSetSim := setIOSSimLocation
	origResetSim := resetIOSSimLocation
	origEnsureTunnel := ensureIOSLocationTunnel
	origNewService := newIOSLocationService
	origEnsureWDA := ensureIOSWDAForLocation
	t.Cleanup(func() {
		getIOSLockdownDevice = origGetLockdown
		setIOSSimLocation = origSetSim
		resetIOSSimLocation = origResetSim
		ensureIOSLocationTunnel = origEnsureTunnel
		newIOSLocationService = origNewService
		ensureIOSWDAForLocation = origEnsureWDA
	})

	getIOSLockdownDevice = func(got string) (goios.DeviceEntry, error) {
		assert.Equal(t, udid, got)
		return goios.DeviceEntry{Properties: goios.DeviceProperties{SerialNumber: got}}, nil
	}
	var gotLat, gotLon string
	setCalls, resetCalls := 0, 0
	setIOSSimLocation = func(device goios.DeviceEntry, lat, lon string) error {
		setCalls++
		gotLat, gotLon = lat, lon
		return nil
	}
	resetIOSSimLocation = func(device goios.DeviceEntry) error {
		resetCalls++
		return nil
	}
	ensureIOSLocationTunnel = func(string) error {
		t.Fatal("legacy simlocation must not touch the RSD tunnel")
		return nil
	}
	newIOSLocationService = func(goios.DeviceEntry) (iosLocationSimulationService, error) {
		t.Fatal("legacy simlocation must not connect instruments")
		return nil, nil
	}
	ensureIOSWDAForLocation = func(*IOSDevice) error {
		t.Fatal("physical location must not touch WebDriverAgent")
		return nil
	}

	device := &IOSDevice{udid: udid}
	require.NoError(t, device.SetLocation(core.DeviceLocation{Latitude: 31.2304, Longitude: 121.4737}))
	assert.Equal(t, 1, setCalls)
	assert.Equal(t, "31.2304", gotLat)
	assert.Equal(t, "121.4737", gotLon)

	require.NoError(t, device.ClearLocation())
	assert.Equal(t, 1, resetCalls)
}

func TestLegacySimLocationRetriesOnceOnFailure(t *testing.T) {
	udid := "00008110-000A1C2E0A888100"
	setPhysicalIOSVersionForTest(t, udid, "16.7")
	origGetLockdown := getIOSLockdownDevice
	origSetSim := setIOSSimLocation
	origResetSim := resetIOSSimLocation
	t.Cleanup(func() {
		getIOSLockdownDevice = origGetLockdown
		setIOSSimLocation = origSetSim
		resetIOSSimLocation = origResetSim
	})

	deviceLookups := 0
	getIOSLockdownDevice = func(got string) (goios.DeviceEntry, error) {
		deviceLookups++
		return goios.DeviceEntry{Properties: goios.DeviceProperties{SerialNumber: got}}, nil
	}
	setCalls, resetCalls := 0, 0
	setFailures, resetFailures := 1, 2
	setIOSSimLocation = func(goios.DeviceEntry, string, string) error {
		setCalls++
		if setCalls <= setFailures {
			return errors.New("lockdown offline")
		}
		return nil
	}
	resetIOSSimLocation = func(goios.DeviceEntry) error {
		resetCalls++
		if resetCalls <= resetFailures {
			return errors.New("lockdown offline")
		}
		return nil
	}

	device := &IOSDevice{udid: udid}
	require.NoError(t, device.SetLocation(core.DeviceLocation{Latitude: 1, Longitude: 2}))
	assert.Equal(t, 2, setCalls)
	assert.Equal(t, 2, deviceLookups)

	require.Error(t, device.ClearLocation())
	assert.Equal(t, 2, resetCalls)

	require.NoError(t, device.ClearLocation())
	assert.Equal(t, 3, resetCalls)
}

func TestPhysicalLocationUnknownVersionDispatch(t *testing.T) {
	t.Run("retries empty cached version lookup", func(t *testing.T) {
		udid := "00008110-000A1C2E0A888121"
		originalLookup := iosPhysicalInfoLookup
		lookupCalls := 0
		iosPhysicalInfoLookup = func(got string) iosPhysicalInfo {
			if got != udid {
				t.Errorf("version lookup for %q, want %q", got, udid)
			}
			lookupCalls++
			if lookupCalls == 1 {
				return iosPhysicalInfo{}
			}
			return iosPhysicalInfo{version: "18.2"}
		}
		resetIOSVersionCacheForTest()
		resetIOSLocationCachesForTest()
		t.Cleanup(func() {
			iosPhysicalInfoLookup = originalLookup
			resetIOSVersionCacheForTest()
			resetIOSLocationCachesForTest()
		})

		origEnsureTunnel := ensureIOSLocationTunnel
		origGetRSD := getIOSRSDDevice
		origNewService := newIOSLocationService
		origGetLockdown := getIOSLockdownDevice
		origEnsureWDA := ensureIOSWDAForLocation
		t.Cleanup(func() {
			ensureIOSLocationTunnel = origEnsureTunnel
			getIOSRSDDevice = origGetRSD
			newIOSLocationService = origNewService
			getIOSLockdownDevice = origGetLockdown
			ensureIOSWDAForLocation = origEnsureWDA
		})
		ensureIOSLocationTunnel = func(string) error { return nil }
		getIOSRSDDevice = func(got string) (goios.DeviceEntry, error) {
			return goios.DeviceEntry{
				Properties: goios.DeviceProperties{SerialNumber: got},
				Rsd:        fakeLocationRSDProvider{},
			}, nil
		}
		svc := &fakeIOSLocationService{}
		newIOSLocationService = func(goios.DeviceEntry) (iosLocationSimulationService, error) {
			return svc, nil
		}
		getIOSLockdownDevice = func(string) (goios.DeviceEntry, error) {
			t.Fatal("retried iOS 18.2 version must use RSD, not legacy simlocation")
			return goios.DeviceEntry{}, nil
		}
		ensureIOSWDAForLocation = func(*IOSDevice) error {
			t.Fatal("physical location must not touch WebDriverAgent")
			return nil
		}

		require.NoError(t, (&IOSDevice{udid: udid}).SetLocation(core.DeviceLocation{Latitude: 1, Longitude: 2}))
		assert.Equal(t, 2, lookupCalls)
		assert.Equal(t, 1, svc.startCalls)
	})

	t.Run("probes RSD when version stays unknown", func(t *testing.T) {
		udid := "00008110-000A1C2E0A888122"
		originalLookup := iosPhysicalInfoLookup
		iosPhysicalInfoLookup = func(string) iosPhysicalInfo { return iosPhysicalInfo{} }
		resetIOSVersionCacheForTest()
		resetIOSLocationCachesForTest()
		t.Cleanup(func() {
			iosPhysicalInfoLookup = originalLookup
			resetIOSVersionCacheForTest()
			resetIOSLocationCachesForTest()
		})

		origEnsureTunnel := ensureIOSLocationTunnel
		origCheckTunnel := checkIOSLocationTunnelForDevice
		origGetRSD := getIOSRSDDevice
		origNewService := newIOSLocationService
		origGetLockdown := getIOSLockdownDevice
		origEnsureWDA := ensureIOSWDAForLocation
		t.Cleanup(func() {
			ensureIOSLocationTunnel = origEnsureTunnel
			checkIOSLocationTunnelForDevice = origCheckTunnel
			getIOSRSDDevice = origGetRSD
			newIOSLocationService = origNewService
			getIOSLockdownDevice = origGetLockdown
			ensureIOSWDAForLocation = origEnsureWDA
		})
		ensureIOSLocationTunnel = func(string) error { return nil }
		checkIOSLocationTunnelForDevice = func(string) bool { return true }
		rsdLookups := 0
		getIOSRSDDevice = func(got string) (goios.DeviceEntry, error) {
			rsdLookups++
			return goios.DeviceEntry{
				Properties: goios.DeviceProperties{SerialNumber: got},
				Rsd:        fakeLocationRSDProvider{},
			}, nil
		}
		svc := &fakeIOSLocationService{}
		newIOSLocationService = func(goios.DeviceEntry) (iosLocationSimulationService, error) {
			return svc, nil
		}
		getIOSLockdownDevice = func(string) (goios.DeviceEntry, error) {
			t.Fatal("unknown-version RSD device must not use legacy simlocation")
			return goios.DeviceEntry{}, nil
		}
		ensureIOSWDAForLocation = func(*IOSDevice) error {
			t.Fatal("physical location must not touch WebDriverAgent")
			return nil
		}

		require.NoError(t, (&IOSDevice{udid: udid}).SetLocation(core.DeviceLocation{Latitude: 1, Longitude: 2}))
		assert.GreaterOrEqual(t, rsdLookups, 2)
		assert.Equal(t, 1, svc.startCalls)
	})

	t.Run("falls back to legacy when RSD is unavailable", func(t *testing.T) {
		udid := "00008110-000A1C2E0A888123"
		originalLookup := iosPhysicalInfoLookup
		iosPhysicalInfoLookup = func(string) iosPhysicalInfo { return iosPhysicalInfo{} }
		resetIOSVersionCacheForTest()
		resetIOSLocationCachesForTest()
		t.Cleanup(func() {
			iosPhysicalInfoLookup = originalLookup
			resetIOSVersionCacheForTest()
			resetIOSLocationCachesForTest()
		})

		origEnsureTunnel := ensureIOSLocationTunnel
		origCheckTunnel := checkIOSLocationTunnelForDevice
		origGetRSD := getIOSRSDDevice
		origGetLockdown := getIOSLockdownDevice
		origSetSim := setIOSSimLocation
		t.Cleanup(func() {
			ensureIOSLocationTunnel = origEnsureTunnel
			checkIOSLocationTunnelForDevice = origCheckTunnel
			getIOSRSDDevice = origGetRSD
			getIOSLockdownDevice = origGetLockdown
			setIOSSimLocation = origSetSim
		})
		checkIOSLocationTunnelForDevice = func(string) bool { return false }
		ensureIOSLocationTunnel = func(string) error {
			t.Fatal("unknown-version probe must not restart the shared tunnel")
			return nil
		}
		getIOSRSDDevice = func(string) (goios.DeviceEntry, error) {
			t.Fatal("unknown-version probe without a tunnel entry must not query RSD")
			return goios.DeviceEntry{}, nil
		}
		getIOSLockdownDevice = func(got string) (goios.DeviceEntry, error) {
			return goios.DeviceEntry{Properties: goios.DeviceProperties{SerialNumber: got}}, nil
		}
		setCalls := 0
		setIOSSimLocation = func(goios.DeviceEntry, string, string) error {
			setCalls++
			return nil
		}

		require.NoError(t, (&IOSDevice{udid: udid}).SetLocation(core.DeviceLocation{Latitude: 1, Longitude: 2}))
		assert.Equal(t, 1, setCalls)
	})
}

func TestIOSPhysicalLocationDispatchNativeControl(t *testing.T) {
	udid := "00008110-000A1C2E0A888111"
	setPhysicalIOSVersionForTest(t, udid, "27.3")
	origEnsureWDA := ensureIOSWDAForLocation
	origEnsureTunnel := ensureIOSLocationTunnel
	origGetLockdown := getIOSLockdownDevice
	t.Cleanup(func() {
		ensureIOSWDAForLocation = origEnsureWDA
		ensureIOSLocationTunnel = origEnsureTunnel
		getIOSLockdownDevice = origGetLockdown
	})
	ensureIOSWDAForLocation = func(*IOSDevice) error {
		t.Fatal("native location must not touch WebDriverAgent")
		return nil
	}
	ensureIOSLocationTunnel = func(string) error {
		t.Fatal("native location must not start the instruments path")
		return nil
	}
	getIOSLockdownDevice = func(string) (goios.DeviceEntry, error) {
		t.Fatal("native location must not use simlocation")
		return goios.DeviceEntry{}, nil
	}

	ctl := &recordingNativeControl{}
	device := &IOSDevice{udid: udid, nativeCtl: ctl}
	require.NoError(t, device.SetLocation(core.DeviceLocation{Latitude: 31.2304, Longitude: 121.4737}))
	assert.Equal(t, 1, ctl.ensureCalls)
	assert.Equal(t, 1, ctl.setCalls)
	assert.InDelta(t, 31.2304, ctl.lat, 1e-9)
	assert.InDelta(t, 121.4737, ctl.lon, 1e-9)

	require.NoError(t, device.ClearLocation())
	assert.Equal(t, 1, ctl.clearCalls)
}

func TestWDASimulatedLocation(t *testing.T) {
	var methods []string
	var bodies []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		methods = append(methods, r.Method)
		bodies = append(bodies, string(body))
		assert.Equal(t, "/wda/simulatedLocation", r.URL.Path)
		if r.Method == http.MethodPost {
			assert.Equal(t, "application/json", r.Header.Get("Content-Type"))
		}
		_, _ = w.Write([]byte(`{"value":null}`))
	}))
	defer srv.Close()

	client := NewWDAClient(srv.URL)
	altitude := 12.5
	require.NoError(t, client.SetLocation(core.DeviceLocation{Latitude: 31.2304, Longitude: 121.4737, Altitude: &altitude}))
	require.NoError(t, client.SetLocation(core.DeviceLocation{Latitude: 1, Longitude: 2}))
	require.NoError(t, client.ClearLocation())

	assert.Equal(t, []string{http.MethodPost, http.MethodPost, http.MethodDelete}, methods)
	var payload map[string]any
	require.NoError(t, json.Unmarshal([]byte(bodies[0]), &payload))
	assert.InDelta(t, 31.2304, payload["latitude"], 1e-9)
	assert.InDelta(t, 121.4737, payload["longitude"], 1e-9)
	assert.InDelta(t, 12.5, payload["altitude"], 1e-9)

	var withoutAltitude map[string]any
	require.NoError(t, json.Unmarshal([]byte(bodies[1]), &withoutAltitude))
	assert.NotContains(t, withoutAltitude, "altitude")
}

func TestWDASimulatedLocationError(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{"value":{"error":"invalid argument","message":"bad coordinate"}}`))
	}))
	defer srv.Close()

	client := NewWDAClient(srv.URL)
	err := client.SetLocation(core.DeviceLocation{Latitude: 1, Longitude: 2})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "bad coordinate")
}

func TestVPhoneSetLocation(t *testing.T) {
	clearVPhoneCaches(t)
	udid := "0000FE01-9F706D2A0802C953"
	var setParams map[string]any
	cleared := false
	server := newVPhoneTestServer(t, func(t *testing.T, req map[string]any) string {
		switch req["t"] {
		case "ping":
			return `{"ok":true}` + "\n"
		}
		switch req["method"] {
		case "location.set":
			setParams = req["params"].(map[string]any)
			return `{"ok":true,"result":{"simulating":true}}` + "\n"
		case "location.clear":
			cleared = true
			return `{"ok":true,"result":{"simulating":false}}` + "\n"
		}
		t.Errorf("unexpected request %v", req)
		return `{"ok":false,"error":"unexpected"}` + "\n"
	})
	vphoneStubCLI(t, udid, server.socketPath)

	device := &IOSDevice{udid: udid, vphone: true}
	altitude := 12.5
	require.NoError(t, device.SetLocation(core.DeviceLocation{Latitude: 31.2304, Longitude: 121.4737, Altitude: &altitude}))
	require.NotNil(t, setParams)
	assert.InDelta(t, 31.2304, setParams["latitude"], 1e-9)
	assert.InDelta(t, 121.4737, setParams["longitude"], 1e-9)
	assert.InDelta(t, 12.5, setParams["altitude"], 1e-9)

	require.NoError(t, device.ClearLocation())
	assert.True(t, cleared)
}
