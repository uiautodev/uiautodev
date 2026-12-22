package ios

import (
	"fmt"
	"strconv"
	"sync"

	"github.com/danielpaulus/go-ios/ios"
	"github.com/danielpaulus/go-ios/ios/instruments"
	"github.com/danielpaulus/go-ios/ios/simlocation"

	"github.com/uiautodev/uiautodev/webserver/device/ios/iosnative"
)

const iosRSDLocationMinMajor = 17

type iosPhysicalLocationPath int

const (
	iosPhysicalLocationLegacy iosPhysicalLocationPath = iota
	iosPhysicalLocationRSD
	iosPhysicalLocationNative
	iosPhysicalLocationUnknown
)

// iosLocationSimulationService is the go-ios instruments location surface.
// The real *instruments.LocationSimulationService closes its DTX connection
// after a successful StopSimulateLocation.
type iosLocationSimulationService interface {
	StartSimulateLocation(lat, lon float64) error
	StopSimulateLocation() error
	Close()
}

// These seams keep the go-ios device lookups and connections replaceable in
// tests and avoid touching WebDriverAgent for physical device location.
var (
	ensureIOSLocationTunnel         = EnsureIOSUserspaceTunnelForDevice
	checkIOSLocationTunnelForDevice = CheckIOSUserspaceTunnelForDevice
	getIOSRSDDevice                 = getDeviceWithRsdProvider
	newIOSLocationService           = func(device ios.DeviceEntry) (iosLocationSimulationService, error) {
		return instruments.NewLocationSimulationService(device)
	}

	getIOSLockdownDevice = ios.GetDevice
	setIOSSimLocation    = simlocation.SetLocation
	resetIOSSimLocation  = simlocation.ResetLocation
)

var (
	rsdLocationSessionsMu sync.Mutex
	rsdLocationSessions   = map[string]*rsdLocationSession{}
	simLocationStatesMu   sync.Mutex
	simLocationStates     = map[string]*simLocationState{}
)

func physicalLocationPath(version string) iosPhysicalLocationPath {
	major := iosMajorVersion(version)
	switch {
	case major >= iosnative.NativeControlMinMajorVersion:
		return iosPhysicalLocationNative
	case major >= iosRSDLocationMinMajor:
		return iosPhysicalLocationRSD
	case major > 0:
		return iosPhysicalLocationLegacy
	default:
		return iosPhysicalLocationUnknown
	}
}

func resolvePhysicalLocationPath(udid, cachedVersion string) iosPhysicalLocationPath {
	if path := physicalLocationPath(cachedVersion); path != iosPhysicalLocationUnknown {
		return path
	}
	// cachedIOSVersion caches empty results for a minute, so retry the lookup
	// directly before deciding how to reach an unknown-version device.
	if version := lookupPhysicalIOSVersionTimed(udid); version != "" {
		rememberPhysicalIOSVersion(udid, version)
		if path := physicalLocationPath(version); path != iosPhysicalLocationUnknown {
			return path
		}
	}
	// Still unknown: prefer RSD instruments (iOS 17+) when an RSD device is
	// reachable, and only use lockdown simulatelocation when none is exposed.
	if iosPhysicalRSDAvailable(udid) {
		return iosPhysicalLocationRSD
	}
	return iosPhysicalLocationLegacy
}

func iosPhysicalRSDAvailable(udid string) bool {
	// Probe only the existing tunnel entry: restarting the machine-wide
	// userspace tunnel for an unknown-version device would interrupt other
	// iOS devices' RSD/CoreDevice sessions.
	if !checkIOSLocationTunnelForDevice(udid) {
		return false
	}
	device, err := getIOSRSDDevice(udid)
	return err == nil && device.SupportsRsd()
}

func sharedRSDLocationSession(udid string) *rsdLocationSession {
	rsdLocationSessionsMu.Lock()
	defer rsdLocationSessionsMu.Unlock()
	if session, ok := rsdLocationSessions[udid]; ok {
		return session
	}
	session := &rsdLocationSession{udid: udid}
	rsdLocationSessions[udid] = session
	return session
}

type rsdLocationSession struct {
	udid string

	mu  sync.Mutex
	svc iosLocationSimulationService
}

func (s *rsdLocationSession) SetLocation(lat, lon float64) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.withServiceLocked(false, func(svc iosLocationSimulationService) error {
		return svc.StartSimulateLocation(lat, lon)
	}); err != nil {
		return fmt.Errorf("simulate location: %w", err)
	}
	return nil
}

func (s *rsdLocationSession) ClearLocation() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.withServiceLocked(true, func(svc iosLocationSimulationService) error {
		return svc.StopSimulateLocation()
	}); err != nil {
		return fmt.Errorf("clear location: %w", err)
	}
	return nil
}

func (s *rsdLocationSession) withServiceLocked(releaseOnSuccess bool, op func(iosLocationSimulationService) error) error {
	var lastErr error
	for attempt := 0; attempt < 2; attempt++ {
		if s.svc == nil {
			svc, err := s.connectLocked()
			if err != nil {
				lastErr = err
				continue
			}
			s.svc = svc
		}
		svc := s.svc
		if err := op(svc); err != nil {
			lastErr = err
			s.invalidateLocked()
			continue
		}
		if releaseOnSuccess {
			// StopSimulateLocation closes the DTX connection on success.
			s.svc = nil
		}
		return nil
	}
	return lastErr
}

func (s *rsdLocationSession) connectLocked() (iosLocationSimulationService, error) {
	if err := ensureIOSLocationTunnel(s.udid); err != nil {
		return nil, fmt.Errorf("ensure iOS tunnel for %s: %w", s.udid, err)
	}
	device, err := getIOSRSDDevice(s.udid)
	if err != nil {
		return nil, err
	}
	if !device.SupportsRsd() {
		return nil, fmt.Errorf("device %s does not expose RSD developer services", s.udid)
	}
	svc, err := newIOSLocationService(device)
	if err != nil {
		return nil, fmt.Errorf("connect location simulation: %w", err)
	}
	return svc, nil
}

func (s *rsdLocationSession) invalidateLocked() {
	svc := s.svc
	s.svc = nil
	if svc != nil {
		svc.Close()
	}
}

func sharedSimLocationState(udid string) *simLocationState {
	simLocationStatesMu.Lock()
	defer simLocationStatesMu.Unlock()
	if state, ok := simLocationStates[udid]; ok {
		return state
	}
	state := &simLocationState{}
	simLocationStates[udid] = state
	return state
}

type simLocationState struct {
	mu sync.Mutex
}

func (s *simLocationState) SetLocation(udid string, lat, lon float64) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	latText := strconv.FormatFloat(lat, 'f', -1, 64)
	lonText := strconv.FormatFloat(lon, 'f', -1, 64)
	err := retryIOSLocationOnce(func() error {
		device, err := getIOSLockdownDevice(udid)
		if err != nil {
			return err
		}
		return setIOSSimLocation(device, latText, lonText)
	})
	if err != nil {
		return fmt.Errorf("simulate location: %w", err)
	}
	return nil
}

func (s *simLocationState) ClearLocation(udid string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	err := retryIOSLocationOnce(func() error {
		device, err := getIOSLockdownDevice(udid)
		if err != nil {
			return err
		}
		return resetIOSSimLocation(device)
	})
	if err != nil {
		return fmt.Errorf("clear location: %w", err)
	}
	return nil
}

func retryIOSLocationOnce(op func() error) error {
	if err := op(); err == nil {
		return nil
	}
	return op()
}
