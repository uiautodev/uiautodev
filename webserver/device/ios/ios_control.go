package ios

import (
	"context"
	"errors"

	"github.com/uiautodev/uiautodev/webserver/device/ios/iosnative"
)

// HandleControlMessage applies a live touch event sent over the screen frames
// websocket on iOS 27+ native control devices.
func (d *IOSDevice) HandleControlMessage(ctx context.Context, data []byte) error {
	if !d.usesIOSNativeControl() {
		return errors.New("live touch control is not supported on this device")
	}
	if err := d.ensureNativeControl(); err != nil {
		return err
	}
	return iosnative.HandleTouchControl(ctx, d.udid, data)
}

// ReleaseControl releases a finger still pressed when the screen frames
// websocket closes.
func (d *IOSDevice) ReleaseControl(ctx context.Context) error {
	if !d.usesIOSNativeControl() {
		return nil
	}
	return iosnative.ReleaseTouchControl(ctx, d.udid)
}
