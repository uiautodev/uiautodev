package ios

import (
	"context"
	"strings"

	"github.com/uiautodev/uiautodev/webserver/device/internal/core"
)

// simulatorOpenURL opens rawURL on a booted simulator.
func simulatorOpenURL(udid, rawURL string) error {
	ctx, cancel := context.WithTimeout(context.Background(), simulatorToolTimeout)
	defer cancel()
	_, err := runSimctl(ctx, "openurl", udid, rawURL)
	return err
}

// OpenURL opens rawURL on an iOS simulator or vphone machine. Physical iOS
// devices have no supported API for opening URLs and return
// ErrOpenURLUnsupported.
func (d *IOSDevice) OpenURL(rawURL string) error {
	rawURL = strings.TrimSpace(rawURL)
	if err := core.ValidateOpenURL(rawURL); err != nil {
		return err
	}
	if d.vphone {
		return vphoneOpenURL(d.udid, rawURL)
	}
	if d.simulator {
		return simulatorOpenURL(d.udid, rawURL)
	}
	return core.ErrOpenURLUnsupported
}
