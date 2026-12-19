package iosnative

import (
	"context"
	"encoding/json"
	"fmt"
)

const nativeTouchControlType = "touch"

type nativeTouchAction string

const (
	nativeTouchDown nativeTouchAction = "down"
	nativeTouchMove nativeTouchAction = "move"
	nativeTouchUp   nativeTouchAction = "up"
)

func (a nativeTouchAction) Valid() bool {
	switch a {
	case nativeTouchDown, nativeTouchMove, nativeTouchUp:
		return true
	default:
		return false
	}
}

type nativeTouchControlMessage struct {
	Type         string            `json:"type"`
	Action       nativeTouchAction `json:"action"`
	X            float64           `json:"x"`
	Y            float64           `json:"y"`
	ScreenWidth  float64           `json:"screenWidth"`
	ScreenHeight float64           `json:"screenHeight"`
}

// HandleControlMessage applies a live touch event from the screen frames
// websocket. Coordinates arrive in streamed frame pixels of the display as
// the browser shows it (rotated when the interface is landscape); they are
// converted back to the device's portrait touch space before the HID report.
// rotation is the cached interface rotation from the orientation sampler.
func (n *iosNativeClient) HandleControlMessage(_ context.Context, data []byte, rotation int) error {
	var msg nativeTouchControlMessage
	if err := json.Unmarshal(data, &msg); err != nil {
		return fmt.Errorf("parse native touch control message: %w", err)
	}
	if msg.Type != nativeTouchControlType {
		return fmt.Errorf("unknown native touch control message type: %q", msg.Type)
	}
	if !msg.Action.Valid() {
		return fmt.Errorf("unknown native touch action: %q", msg.Action)
	}
	if msg.ScreenWidth <= 0 || msg.ScreenHeight <= 0 {
		return fmt.Errorf("invalid native touch screen size: %gx%g", msg.ScreenWidth, msg.ScreenHeight)
	}
	px := clampUnit(msg.X / msg.ScreenWidth)
	py := clampUnit(msg.Y / msg.ScreenHeight)
	x, y := rotatePointToPortrait(px, py, rotation)
	return n.handleNativeTouch(msg.Action, x, y)
}

// rotatePointToPortrait maps a point given in the current interface layout
// (rotation degrees clockwise from the portrait top edge) back to the device's
// portrait coordinate space, matching iphone-control's Rotation::to_portrait.
// All values are 0..1 fractions of the respective screen sides.
func rotatePointToPortrait(x, y float64, rotation int) (float64, float64) {
	switch ((rotation % 360) + 360) % 360 {
	case 90:
		// Interface top edge points right: portrait (x, y) = (y, 1-x).
		return y, 1 - x
	case 180:
		return 1 - x, 1 - y
	case 270:
		// Interface top edge points left: portrait (x, y) = (1-y, x).
		return 1 - y, x
	default:
		return x, y
	}
}

// touchCtl can be replaced in tests to observe Touch calls without a device.
var touchCtl NativeControl

func (n *iosNativeClient) handleNativeTouch(phase nativeTouchAction, x, y float64) error {
	n.touchMu.Lock()
	defer n.touchMu.Unlock()
	ctl := NativeControl(n)
	if touchCtl != nil {
		ctl = touchCtl
	}
	switch phase {
	case nativeTouchMove:
		if !n.touchDown {
			return nil
		}
		if err := ctl.Touch(phase, x, y); err != nil {
			return err
		}
		n.touchX, n.touchY = x, y
		return nil
	case nativeTouchUp:
		if !n.touchDown {
			return nil
		}
		if err := ctl.Touch(phase, x, y); err != nil {
			return err
		}
		n.touchDown = false
		n.touchX, n.touchY = x, y
		return nil
	case nativeTouchDown:
		if n.touchDown {
			if err := ctl.Touch(nativeTouchUp, n.touchX, n.touchY); err != nil {
				return err
			}
			n.touchDown = false
		}
		if err := ctl.Touch(phase, x, y); err != nil {
			return err
		}
		n.touchDown = true
		n.touchX, n.touchY = x, y
		return nil
	default:
		return fmt.Errorf("unknown native touch action: %q", phase)
	}
}

// ReleaseControl lifts a finger still pressed when the screen websocket ends.
func (n *iosNativeClient) ReleaseControl(_ context.Context) error {
	n.touchMu.Lock()
	defer n.touchMu.Unlock()
	if !n.touchDown {
		return nil
	}
	ctl := NativeControl(n)
	if touchCtl != nil {
		ctl = touchCtl
	}
	if err := ctl.Touch(nativeTouchUp, n.touchX, n.touchY); err != nil {
		return err
	}
	n.touchDown = false
	return nil
}

func normalizeNativeFraction(value float64) uint16 {
	if value < 0 {
		value = 0
	} else if value > 1 {
		value = 1
	}
	return uint16(value*65535 + 0.5)
}

func (h *nativeHIDClient) Touch(phase nativeTouchAction, x, y float64) error {
	state := nativeTouchContact
	if phase == nativeTouchUp {
		state = nativeTouchRelease
	}
	return h.sendReport(nativeMainTouchscreenID, buildNativeTouchscreenReport(
		state,
		normalizeNativeFraction(x),
		normalizeNativeFraction(y),
		nativeMonotonicTimestamp(),
	))
}

func (n *iosNativeClient) Touch(phase nativeTouchAction, x, y float64) error {
	hid, err := n.hidClient()
	if err != nil {
		return err
	}
	return hid.Touch(phase, x, y)
}

// clampUnit limits a normalized coordinate to the 0..1 range.
func clampUnit(v float64) float64 {
	if v < 0 {
		return 0
	}
	if v > 1 {
		return 1
	}
	return v
}

// HandleTouchControl applies a live touch control message using the interface
// rotation currently cached for the device's screen stream.
func HandleTouchControl(ctx context.Context, udid string, data []byte) error {
	NoteOrientationActivity(udid)
	h := nativeOrientationHubFor(udid)
	h.mu.Lock()
	rotation := 0
	if h.hasLatest {
		rotation = h.latest
	}
	h.mu.Unlock()
	return SharedIOSNativeClient(udid).HandleControlMessage(ctx, data, rotation)
}

// ReleaseTouchControl lifts any finger left pressed by live touch control.
func ReleaseTouchControl(ctx context.Context, udid string) error {
	return SharedIOSNativeClient(udid).ReleaseControl(ctx)
}
