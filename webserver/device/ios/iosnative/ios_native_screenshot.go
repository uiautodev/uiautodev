package iosnative

import (
	"fmt"
	"sync"

	"github.com/danielpaulus/go-ios/ios/instruments"
)

// nativeScreenshotClient keeps one Instruments screenshot channel per device.
// Opening the channel and spawning the helper CLI on every frame dominates the
// old screenshot path; reusing it gives several screenshots per second.
type nativeScreenshotClient struct {
	udid string

	mu  sync.Mutex
	svc *instruments.ScreenshotService
}

var (
	nativeScreenshotClientsMu sync.Mutex
	nativeScreenshotClients   = map[string]*nativeScreenshotClient{}
)

func SharedNativeScreenshotClient(udid string) *nativeScreenshotClient {
	nativeScreenshotClientsMu.Lock()
	defer nativeScreenshotClientsMu.Unlock()
	if client, ok := nativeScreenshotClients[udid]; ok {
		return client
	}
	client := &nativeScreenshotClient{udid: udid}
	nativeScreenshotClients[udid] = client
	return client
}

func (s *nativeScreenshotClient) closeLocked() {
	if s.svc != nil {
		s.svc.Close()
		s.svc = nil
	}
}

// capturePNG returns a full-resolution PNG screenshot. The Instruments
// connection is recreated after a transport failure.
func (s *nativeScreenshotClient) CapturePNG() ([]byte, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	var lastErr error
	for attempt := 0; attempt < 2; attempt++ {
		if s.svc == nil {
			ctl := SharedIOSNativeClient(s.udid)
			if err := ctl.Ensure(); err != nil {
				return nil, err
			}
			device, err := ctl.deviceEntry()
			if err != nil {
				return nil, err
			}
			svc, err := instruments.NewScreenshotService(device)
			if err != nil {
				lastErr = err
				ctl.invalidateDevice()
				continue
			}
			s.svc = svc
		}
		png, err := s.svc.TakeScreenshot()
		if err == nil {
			return png, nil
		}
		lastErr = fmt.Errorf("take screenshot: %w", err)
		s.closeLocked()
		SharedIOSNativeClient(s.udid).invalidateDevice()
	}
	return nil, lastErr
}
