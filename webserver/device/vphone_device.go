package device

import (
	"bytes"
	"context"
	"fmt"
	"image"
	_ "image/jpeg"
	"log/slog"
	"strings"
	"time"

	"github.com/gorilla/websocket"
	"github.com/pkg/errors"
)

// A vphone virtual iPhone reaches uiautodev through usbmuxd like a physical
// device, but it has no WebDriverAgent. Every automation call is served by the
// machine's control socket instead, so IOSDevice routes vphone UDIDs to
// VPhoneClient and skips WDA entirely.

// vphoneClient creates the machine-socket client for a vphone UDID.
func vphoneClient(udid string) (*VPhoneClient, error) {
	return NewVPhoneClient(udid)
}

// vphoneContext bounds one automation call. Streaming screenshot requests
// pass their own deadline, so this only covers the one-shot operations.
func vphoneContext() (context.Context, context.CancelFunc) {
	return context.WithTimeout(context.Background(), vphoneRPCTimeout)
}

// withVPhoneClient builds a client for the UDID, runs fn under the shared
// request deadline and returns fn's error.
func withVPhoneClient(udid string, fn func(ctx context.Context, client *VPhoneClient) error) error {
	client, err := vphoneClient(udid)
	if err != nil {
		return err
	}
	ctx, cancel := vphoneContext()
	defer cancel()
	return fn(ctx, client)
}

// vphoneCheckAlive reports whether the machine answers, for CheckWDA.
func vphoneCheckAlive(udid string) bool {
	client, err := vphoneClient(udid)
	if err != nil {
		return false
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	return client.Ping(ctx) == nil
}

// vphoneInfoProps builds the device info props for a vphone machine, pulling
// the model and iOS version from the machine list when it can.
func vphoneInfoProps(udid string) map[string]interface{} {
	props := map[string]interface{}{
		"udid":   udid,
		"serial": udid,
		"vphone": true,
	}
	ctx, cancel := context.WithTimeout(context.Background(), vphoneExecTimeout)
	defer cancel()
	if machines, err := listVPhoneMachinesCached(ctx); err == nil {
		for _, machine := range machines {
			if machine.UDID != udid {
				continue
			}
			props["name"] = machine.Name
			if machine.RestoreInfo.Device != "" {
				props["model"] = machine.RestoreInfo.Device
			}
			if machine.RestoreInfo.IOS.Version != "" {
				props["os_version"] = machine.RestoreInfo.IOS.Version
			}
			props["state"] = string(VPhoneRunning)
			break
		}
	}
	return props
}

// vphoneScreenSize returns the screen size in points, the same space WDA
// reports; the frontend scales coordinates itself.
func vphoneScreenSize(udid string) (int, int, error) {
	var width, height int
	err := withVPhoneClient(udid, func(ctx context.Context, client *VPhoneClient) error {
		screen, err := client.ScreenSize(ctx)
		if err != nil {
			return err
		}
		width, height = screen.Width, screen.Height
		return nil
	})
	return width, height, err
}

// errVPhoneHomeScreenTree reports the known vphoned limitation: accessibility
// snapshots need a verified foreground app, and the Home Screen (SpringBoard)
// cannot be verified.
var errVPhoneHomeScreenTree = errors.New("vphone cannot dump the UI tree on the Home Screen; open an app first")

// vphoneScreenshot captures one JPEG frame and decodes it into an image.
func vphoneScreenshot(udid string, maxDimension int) (image.Image, error) {
	var img image.Image
	err := withVPhoneClient(udid, func(ctx context.Context, client *VPhoneClient) error {
		if _, _, err := vphoneAwakeScreen(ctx, client); err != nil {
			return err
		}
		data, err := client.Screenshot(ctx, maxDimension, 0)
		if err != nil {
			return err
		}
		decoded, _, err := image.Decode(bytes.NewReader(data))
		if err != nil {
			return errors.Wrap(err, "decode vphone screenshot")
		}
		img = decoded
		return nil
	})
	return img, err
}

// vphoneUITreeDump dumps the accessibility tree of the frontmost app.
func vphoneUITreeDump(udid string) (*Node, error) {
	var root *Node
	err := withVPhoneClient(udid, func(ctx context.Context, client *VPhoneClient) error {
		if _, _, err := vphoneAwakeScreen(ctx, client); err != nil {
			return err
		}
		tree, err := client.UITree(ctx, 0)
		if err != nil && strings.Contains(err.Error(), "Cannot verify the foreground application") {
			return errVPhoneHomeScreenTree
		}
		if err != nil {
			return err
		}
		root = tree
		return nil
	})
	return root, err
}

// vphoneStreamFrameInterval paces the live view. A scaled screenshot round
// trip on the machine socket takes about 30-40 ms while the screen animates, so
// this targets roughly 25-30 fps.
const vphoneStreamFrameInterval = 33 * time.Millisecond

// vphoneStreamMaxDimension matches the device page canvas: it is about 300 CSS
// pixels wide, so 640 px covers a 2x display without paying for a full-size
// re-encode on every frame. Screenshots and recordings use the full resolution
// through Screenshot() instead.
const vphoneStreamMaxDimension = 640

// vphoneScreenshotStream serves the websocket screen stream by capturing
// screenshots back to back. vphoned has no video server on the machine socket;
// a tight capture loop hits roughly 30 fps, where the previous 300 ms ticker
// felt laggy. Identical frames are skipped, which keeps an idle screen cheap.
func vphoneScreenshotStream(ctx context.Context, udid string, conn *websocket.Conn) error {
	client, err := vphoneClient(udid)
	if err != nil {
		return err
	}
	// A vphone guest auto-locks and turns its display off when idle, and an
	// off display captures as a pure black frame. Wake it once when the live
	// view opens so the page shows the screen instead of black.
	wakeCtx, wakeCancel := context.WithTimeout(ctx, 15*time.Second)
	if err := client.Wake(wakeCtx); err != nil && ctx.Err() == nil {
		slog.Debug("vphone wake failed", "udid", udid, "error", err)
	}
	wakeCancel()

	var lastFrame []byte
	for {
		if err := ctx.Err(); err != nil {
			return nil
		}
		frameStart := time.Now()
		frameCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
		data, err := client.Screenshot(frameCtx, vphoneStreamMaxDimension, 0.6)
		cancel()
		if err != nil {
			if ctx.Err() != nil {
				return nil
			}
			slog.Debug("vphone stream frame failed", "udid", udid, "error", err)
			if !sleepUntil(ctx, frameStart.Add(vphoneStreamFrameInterval)) {
				return nil
			}
			continue
		}
		if !bytes.Equal(data, lastFrame) {
			if err := conn.WriteMessage(websocket.BinaryMessage, data); err != nil {
				return err
			}
			lastFrame = append(lastFrame[:0], data...)
		}
		if !sleepUntil(ctx, frameStart.Add(vphoneStreamFrameInterval)) {
			return nil
		}
	}
}

// sleepUntil waits for the deadline, returning false when the context ends
// first. A deadline already in the past returns immediately.
func sleepUntil(ctx context.Context, deadline time.Time) bool {
	wait := time.Until(deadline)
	if wait <= 0 {
		return ctx.Err() == nil
	}
	timer := time.NewTimer(wait)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return false
	case <-timer.C:
		return true
	}
}

// vphoneInputError wraps a failed input call with the machine context for logs.
func vphoneInputError(udid string, err error) error {
	return errors.Wrap(err, fmt.Sprintf("vphone input on %s", udid))
}

// vphoneWakeSettleDelay lets the lock screen finish dismissing after a wake.
// HID events sent into that transition are dropped, which makes the first tap
// after idle look like it did nothing.
const vphoneWakeSettleDelay = 400 * time.Millisecond

// vphoneAwakeScreen wakes a locked or sleeping guest and returns its screen
// plus whether it had to wake. Virtual iPhones auto-lock after a minute of idle
// time, and input or accessibility snapshots sent to a dark screen are silently
// lost. The screen also carries the point-to-pixel scale HID input needs.
func vphoneAwakeScreen(ctx context.Context, client *VPhoneClient) (vphoneScreen, bool, error) {
	screen, err := client.ScreenSize(ctx)
	if err != nil {
		return vphoneScreen{}, false, err
	}
	if !screen.ScreenOff && !screen.Locked {
		return screen, false, nil
	}
	if err := client.Wake(ctx); err != nil {
		return vphoneScreen{}, false, err
	}
	return screen, true, nil
}

// vphoneSettleAfterWake awaits the lock-screen dismissal before sending input.
func vphoneSettleAfterWake(ctx context.Context, woke bool) error {
	if !woke {
		return nil
	}
	timer := time.NewTimer(vphoneWakeSettleDelay)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-timer.C:
		return nil
	}
}

// vphonePixelScale converts screen points to HID pixels, falling back to 1 for
// a guest that does not report a scale.
func vphonePixelScale(screen vphoneScreen) int {
	if screen.Scale <= 0 {
		return 1
	}
	return screen.Scale
}

func vphoneTap(udid string, x, y int) error {
	return withVPhoneClient(udid, func(ctx context.Context, client *VPhoneClient) error {
		screen, woke, err := vphoneAwakeScreen(ctx, client)
		if err != nil {
			return err
		}
		if err := vphoneSettleAfterWake(ctx, woke); err != nil {
			return err
		}
		scale := vphonePixelScale(screen)
		return client.TapPixels(ctx, x*scale, y*scale)
	})
}

func vphoneSwipe(udid string, x1, y1, x2, y2, durationMs int) error {
	return withVPhoneClient(udid, func(ctx context.Context, client *VPhoneClient) error {
		screen, woke, err := vphoneAwakeScreen(ctx, client)
		if err != nil {
			return err
		}
		if err := vphoneSettleAfterWake(ctx, woke); err != nil {
			return err
		}
		scale := vphonePixelScale(screen)
		return client.SwipePixels(ctx, x1*scale, y1*scale, x2*scale, y2*scale, durationMs)
	})
}

func vphoneInputText(udid string, text string) error {
	return withVPhoneClient(udid, func(ctx context.Context, client *VPhoneClient) error {
		_, woke, err := vphoneAwakeScreen(ctx, client)
		if err != nil {
			return err
		}
		if err := vphoneSettleAfterWake(ctx, woke); err != nil {
			return err
		}
		return client.InputText(ctx, text)
	})
}

func vphoneClearText(udid string) error {
	return withVPhoneClient(udid, func(ctx context.Context, client *VPhoneClient) error {
		_, woke, err := vphoneAwakeScreen(ctx, client)
		if err != nil {
			return err
		}
		if err := vphoneSettleAfterWake(ctx, woke); err != nil {
			return err
		}
		return client.ClearText(ctx)
	})
}

func vphonePressKey(udid string, keyName KeyName, metaState MetaState) error {
	return withVPhoneClient(udid, func(ctx context.Context, client *VPhoneClient) error {
		return client.PressKey(ctx, keyName, metaState)
	})
}

func vphoneReadClipboard(udid string) (ClipboardContent, error) {
	var content ClipboardContent
	err := withVPhoneClient(udid, func(ctx context.Context, client *VPhoneClient) error {
		text, err := client.Clipboard(ctx)
		if err != nil {
			return err
		}
		content = ClipboardContent{Kind: ClipboardKindText, Text: text}
		return nil
	})
	return content, err
}

func vphoneWriteClipboard(udid string, content ClipboardContent) error {
	if content.Kind == ClipboardKindImage {
		return ErrClipboardImageUnsupported
	}
	if content.Kind != ClipboardKindText {
		return fmt.Errorf("unsupported clipboard kind %q", content.Kind)
	}
	return withVPhoneClient(udid, func(ctx context.Context, client *VPhoneClient) error {
		return client.SetClipboard(ctx, content.Text)
	})
}

// vphoneListApps returns the installed apps of a vphone machine.
func vphoneListApps(udid string, scope AppScope) ([]vphoneApp, error) {
	var apps []vphoneApp
	err := withVPhoneClient(udid, func(ctx context.Context, client *VPhoneClient) error {
		var err error
		apps, err = client.ListApps(ctx, scope)
		return err
	})
	return apps, err
}

// vphoneStartApp launches an app by bundle id.
func vphoneStartApp(udid, bundleID string) error {
	return withVPhoneClient(udid, func(ctx context.Context, client *VPhoneClient) error {
		return client.LaunchApp(ctx, bundleID)
	})
}

// vphoneStopApp terminates an app by bundle id.
func vphoneStopApp(udid, bundleID string) error {
	return withVPhoneClient(udid, func(ctx context.Context, client *VPhoneClient) error {
		return client.TerminateApp(ctx, bundleID)
	})
}

// vphoneCurrentApp returns the frontmost app.
func vphoneCurrentApp(udid string) (CurrentApp, error) {
	var current CurrentApp
	err := withVPhoneClient(udid, func(ctx context.Context, client *VPhoneClient) error {
		app, err := client.ForegroundApp(ctx)
		if err != nil {
			return err
		}
		current = CurrentApp{AppID: app.BundleID}
		return nil
	})
	return current, err
}

// vphoneInstallApp uploads and installs one IPA. Signing a large bundle takes
// longer than interactive calls, so it uses the install deadline.
func vphoneInstallApp(udid, localPath string, onProgress func(sent, total int64)) error {
	client, err := vphoneClient(udid)
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(context.Background(), appInstallTimeout)
	defer cancel()
	return client.InstallApp(ctx, localPath, onProgress)
}
