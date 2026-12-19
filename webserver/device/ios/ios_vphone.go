package ios

import (
	"context"
	"encoding/json"
	"fmt"
	"sync"

	"github.com/pkg/errors"
	"github.com/uiautodev/uiautodev/webserver/device/internal/core"
)

// A vphone machine is an iOS device with the same controllers a physical iOS
// device has, so the webserver routes stay unchanged; only the transport
// differs. Capabilities that differ by device kind (the clipboard works on
// vphone but not on WDA-driven iOS devices) live on the vphoneDevice wrapper
// so the interface type assertion in the webserver stays truthful.

// vphoneDevice adds the clipboard controller and live touch input to an
// IOSDevice that is backed by a vphone machine.
type vphoneDevice struct {
	*IOSDevice

	// touchMu serializes live touch handling with session cleanup so a
	// disconnect cannot release a finger between a down/move and its reply.
	touchMu   sync.Mutex
	touchDown bool
	touchX    float64
	touchY    float64
}

const vphoneControlTouch = "touch"

var _ interface {
	HandleControlMessage(context.Context, []byte) error
} = (*vphoneDevice)(nil)

// vphoneControlMessage is a control message sent over the screen frames
// websocket, matching the harmony touch message shape.
type vphoneControlMessage struct {
	Type         string           `json:"type"`
	Action       VPhoneTouchPhase `json:"action"`
	X            float64          `json:"x"`
	Y            float64          `json:"y"`
	ScreenWidth  float64          `json:"screenWidth"`
	ScreenHeight float64          `json:"screenHeight"`
}

// HandleControlMessage applies a live touch event sent over the screen frames
// websocket. Coordinates arrive in streamed frame pixels and are converted to
// the 0..1 screen fractions vphoned's input.touch expects.
func (d *vphoneDevice) HandleControlMessage(ctx context.Context, data []byte) error {
	var msg vphoneControlMessage
	if err := json.Unmarshal(data, &msg); err != nil {
		return errors.Wrap(err, "parse vphone control message")
	}
	if msg.Type != vphoneControlTouch {
		return fmt.Errorf("unknown vphone control message type: %q", msg.Type)
	}
	if !msg.Action.Valid() {
		return fmt.Errorf("unknown vphone touch action: %q", msg.Action)
	}
	if msg.ScreenWidth <= 0 || msg.ScreenHeight <= 0 {
		return fmt.Errorf("invalid vphone touch screen size: %gx%g", msg.ScreenWidth, msg.ScreenHeight)
	}
	x := clampUnit(msg.X / msg.ScreenWidth)
	y := clampUnit(msg.Y / msg.ScreenHeight)
	return d.handleTouch(ctx, msg.Action, x, y)
}

// handleTouch normalizes a live touch gesture for the single virtual finger:
// stray moves and ups without a down are dropped, and a repeated down releases
// the previous touch first.
func (d *vphoneDevice) handleTouch(ctx context.Context, phase VPhoneTouchPhase, x, y float64) error {
	d.touchMu.Lock()
	defer d.touchMu.Unlock()
	switch phase {
	case VPhoneTouchMove:
		if !d.touchDown {
			return nil
		}
		if err := vphoneStreamTouch(ctx, d.udid, phase, x, y); err != nil {
			return err
		}
		d.touchX, d.touchY = x, y
		return nil
	case VPhoneTouchUp:
		if !d.touchDown {
			return nil
		}
		if err := vphoneStreamTouch(ctx, d.udid, phase, x, y); err != nil {
			return err
		}
		d.touchDown = false
		d.touchX, d.touchY = x, y
		return nil
	case VPhoneTouchDown:
		if d.touchDown {
			if err := vphoneStreamTouch(ctx, d.udid, VPhoneTouchUp, d.touchX, d.touchY); err != nil {
				return err
			}
			d.touchDown = false
		}
		if err := vphoneStreamTouch(ctx, d.udid, phase, x, y); err != nil {
			return err
		}
		d.touchDown = true
		d.touchX, d.touchY = x, y
		return nil
	default:
		return fmt.Errorf("unknown vphone touch action: %q", phase)
	}
}

// ReleaseControl releases a virtual finger still pressed when the screen
// websocket session ends, so a disconnect or page unload does not leave the
// guest holding the touch down.
func (d *vphoneDevice) ReleaseControl(ctx context.Context) error {
	d.touchMu.Lock()
	defer d.touchMu.Unlock()
	if !d.touchDown {
		return nil
	}
	if err := vphoneStreamTouch(ctx, d.udid, VPhoneTouchUp, d.touchX, d.touchY); err != nil {
		return err
	}
	d.touchDown = false
	return nil
}

// clampUnit limits a normalized coordinate to the 0..1 range vphoned accepts.
func clampUnit(v float64) float64 {
	if v < 0 {
		return 0
	}
	if v > 1 {
		return 1
	}
	return v
}

// NewVPhoneDevice wraps an IOSDevice created for a vphone UDID.
func NewVPhoneDevice(udid string) *vphoneDevice {
	return &vphoneDevice{IOSDevice: NewIOSDevice(udid)}
}

// ReadClipboard reads the guest clipboard text.
func (d *vphoneDevice) ReadClipboard() (core.ClipboardContent, error) {
	return vphoneReadClipboard(d.udid)
}

// WriteClipboard replaces the guest clipboard text.
func (d *vphoneDevice) WriteClipboard(content core.ClipboardContent) error {
	return vphoneWriteClipboard(d.udid, content)
}

// ListApps lists the installed apps of the vphone machine.
func (d *IOSDevice) vphoneListApps(scope core.AppScope) ([]string, error) {
	apps, err := vphoneListApps(d.udid, scope)
	if err != nil {
		return nil, err
	}
	bundleIDs := make([]string, 0, len(apps))
	for _, app := range apps {
		bundleIDs = append(bundleIDs, app.BundleID)
	}
	return bundleIDs, nil
}

// StartApp launches an app by bundle id.
func (d *IOSDevice) vphoneStartApp(appID string) (core.CurrentApp, error) {
	if err := vphoneStartApp(d.udid, appID); err != nil {
		return core.CurrentApp{}, err
	}
	return core.CurrentApp{AppID: appID}, nil
}

// StopApp terminates an app by bundle id.
func (d *IOSDevice) vphoneStopApp(appID string) error {
	return vphoneStopApp(d.udid, appID)
}

// CurrentApp returns the frontmost app.
func (d *IOSDevice) vphoneCurrentApp() (core.CurrentApp, error) {
	return vphoneCurrentApp(d.udid)
}

// UninstallApp uninstalls an app by bundle id.
func (d *IOSDevice) vphoneUninstallApp(appID string) error {
	return vphoneUninstallApp(d.udid, appID)
}

// vphoneInstallApp uploads and installs one IPA through the machine socket.
func (d *IOSDevice) vphoneInstallApp(localPath string) error {
	return vphoneInstallApp(d.udid, localPath)
}

// vphoneInstallAppWithProgress uploads and installs one IPA while reporting
// the upload bytes when the vphone-vm host API is available.
func (d *IOSDevice) vphoneInstallAppWithProgress(localPath string, onProgress func(sent, total int64)) error {
	return vphoneInstallAppWithProgress(d.udid, localPath, onProgress)
}
