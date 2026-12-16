package device

import (
	"context"
	"encoding/json"
	"fmt"

	"github.com/pkg/errors"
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
}

const vphoneControlTouch = "touch"

var _ wsControlHandler = (*vphoneDevice)(nil)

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
	return vphoneStreamTouch(ctx, d.udid, msg.Action, x, y)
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

// newVPhoneDevice wraps an IOSDevice created for a vphone UDID.
func newVPhoneDevice(udid string) *vphoneDevice {
	return &vphoneDevice{IOSDevice: NewIOSDevice(udid)}
}

// ReadClipboard reads the guest clipboard text.
func (d *vphoneDevice) ReadClipboard() (ClipboardContent, error) {
	return vphoneReadClipboard(d.udid)
}

// WriteClipboard replaces the guest clipboard text.
func (d *vphoneDevice) WriteClipboard(content ClipboardContent) error {
	return vphoneWriteClipboard(d.udid, content)
}

// ListApps lists the installed apps of the vphone machine.
func (d *IOSDevice) vphoneListApps(scope AppScope) ([]string, error) {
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
func (d *IOSDevice) vphoneStartApp(appID string) (CurrentApp, error) {
	if err := vphoneStartApp(d.udid, appID); err != nil {
		return CurrentApp{}, err
	}
	return CurrentApp{AppID: appID}, nil
}

// StopApp terminates an app by bundle id.
func (d *IOSDevice) vphoneStopApp(appID string) error {
	return vphoneStopApp(d.udid, appID)
}

// CurrentApp returns the frontmost app.
func (d *IOSDevice) vphoneCurrentApp() (CurrentApp, error) {
	return vphoneCurrentApp(d.udid)
}

// InstallApp uploads and installs one IPA through the machine socket.
func (d *IOSDevice) vphoneInstallApp(localPath string) error {
	return vphoneInstallApp(d.udid, localPath)
}
