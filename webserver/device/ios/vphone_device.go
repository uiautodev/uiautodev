package ios

import (
	"bytes"
	"context"
	"fmt"
	"image"
	_ "image/jpeg"
	"log/slog"
	"strings"
	"sync"
	"time"

	"github.com/gorilla/websocket"
	"github.com/pkg/errors"
	"github.com/uiautodev/uiautodev/webserver/device/internal/core"
)

// A vphone virtual iPhone is discovered from its machine library and driven
// over the machine's control socket; it has no WebDriverAgent. Every automation
// call is served by the machine's control socket instead, so IOSDevice routes
// vphone UDIDs to VPhoneClient and skips WDA entirely.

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
// the product type, model and iOS version from the machine list when it can.
func vphoneInfoProps(udid string) map[string]interface{} {
	props := map[string]interface{}{
		"udid":         udid,
		"serial":       udid,
		"vphone":       true,
		"stream_touch": true,
		"recents":      true,
		"power_button": true,
	}
	ctx, cancel := context.WithTimeout(context.Background(), vphoneExecTimeout)
	defer cancel()
	if machines, err := listVPhoneMachinesCached(ctx); err == nil {
		for _, machine := range machines {
			if machine.UDID != udid {
				continue
			}
			props["name"] = machine.Name
			productType := machine.RestoreInfo.Device
			if productType == "" {
				productType = machine.Device
			}
			if productType != "" {
				props["product_type"] = productType
				props["model"] = iosModelName(productType)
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

// isVPhoneHomeScreenTreeError matches only vphoned's verified-foreground
// failures, not every error mentioning "Cannot verify".
func isVPhoneHomeScreenTreeError(err error) bool {
	if err == nil {
		return false
	}
	message := err.Error()
	return strings.Contains(message, "Cannot verify the foreground application") ||
		strings.Contains(message, "Cannot verify foreground application and PID")
}

// vphoneScreenshot captures one JPEG frame and decodes it into an image.
func vphoneScreenshot(udid string, maxDimension int) (image.Image, error) {
	var img image.Image
	err := withVPhoneClient(udid, func(ctx context.Context, client *VPhoneClient) error {
		_, woke, err := vphoneAwakeScreen(ctx, client)
		if err != nil {
			return err
		}
		// A capture taken while the lock screen is still dismissing shows the
		// lock UI, so wait for the wake to settle like the input paths do.
		if err := vphoneSettleAfterWake(ctx, woke); err != nil {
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
func vphoneUITreeDump(udid string) (*core.Node, error) {
	var root *core.Node
	err := withVPhoneClient(udid, func(ctx context.Context, client *VPhoneClient) error {
		screen, woke, err := vphoneAwakeScreen(ctx, client)
		if err != nil {
			return err
		}
		// A tree dumped during the lock-screen dismissal can carry lock screen
		// elements or fail the foreground-app check, so wait for the wake to
		// settle like the input paths do.
		if err := vphoneSettleAfterWake(ctx, woke); err != nil {
			return err
		}
		tree, err := client.UITree(ctx, 0)
		if err != nil && isVPhoneHomeScreenTreeError(err) {
			return errVPhoneHomeScreenTree
		}
		if err != nil {
			return err
		}
		// Element frames are in screen points. The synthetic root must span the
		// whole screen instead of the bounding box of the elements, because the
		// overlay scales element frames by the root rect; a margin-trimmed root
		// stretches the boxes away from the underlying screenshot.
		if screen.Width > 0 && screen.Height > 0 {
			tree.Rect = core.Rect{X: 0, Y: 0, Width: screen.Width, Height: screen.Height}
		}
		root = tree
		return nil
	})
	return root, err
}

// vphoneStreamFrameInterval only keeps the capture loop from spinning faster
// than the guest can animate. Scaled captures still take about 30-40 ms, so
// this is effectively a 30 fps ceiling rather than a target.
const vphoneStreamFrameInterval = 33 * time.Millisecond

// vphoneStreamMaxDimension bounds every base64 JPEG sent over the machine
// socket and screen websocket. Full-resolution frames are several times larger
// per frame and overwhelm remote or slow live-view clients; 960 px stays sharp
// on the device page canvas while keeping the host and browser cost bounded.
const vphoneStreamMaxDimension = 960

// vphoneStreamWakeInterval re-checks the screen state while the live view runs
// when the guest could not be switched to Auto-Lock Never. An off display
// captures as pure black, so a stream open longer than the idle timeout would
// otherwise freeze on a black frame. One device.screen round trip per wake
// check is cheap next to the capture loop. It is a variable so tests can shrink
// it.
var vphoneStreamWakeInterval = 30 * time.Second

type vphoneAutoLockSession struct {
	mu    sync.Mutex
	refs  int
	lease vphoneAutoLockLease
}

var (
	vphoneAutoLockSessionsMu sync.Mutex
	vphoneAutoLockSessions   = map[string]*vphoneAutoLockSession{}
)

func vphoneAutoLockSessionFor(udid string) *vphoneAutoLockSession {
	vphoneAutoLockSessionsMu.Lock()
	defer vphoneAutoLockSessionsMu.Unlock()
	session, ok := vphoneAutoLockSessions[udid]
	if !ok {
		session = &vphoneAutoLockSession{}
		vphoneAutoLockSessions[udid] = session
	}
	return session
}

// vphoneHoldAutoLockNever disables the guest's idle auto-lock for one live
// view stream. Concurrent streams on the same machine share one lease, and the
// previous timeout is restored when the last stream ends so merely opening the
// live view does not permanently change the guest.
func vphoneHoldAutoLockNever(ctx context.Context, udid string, client *VPhoneClient) (bool, func()) {
	session := vphoneAutoLockSessionFor(udid)
	session.mu.Lock()
	defer session.mu.Unlock()
	if session.refs > 0 {
		session.refs++
		return true, func() { vphoneReleaseAutoLock(udid, client) }
	}
	lease, err := client.DisableAutoLock(ctx)
	if err != nil {
		return false, func() {}
	}
	if !lease.changed {
		// Already set to Never by the user; never restore over it.
		return true, func() {}
	}
	session.lease = lease
	session.refs = 1
	return true, func() { vphoneReleaseAutoLock(udid, client) }
}

func vphoneReleaseAutoLock(udid string, client *VPhoneClient) {
	session := vphoneAutoLockSessionFor(udid)
	session.mu.Lock()
	defer session.mu.Unlock()
	if session.refs <= 0 {
		return
	}
	session.refs--
	if session.refs > 0 {
		return
	}
	lease := session.lease
	session.lease = vphoneAutoLockLease{}
	if !lease.changed {
		return
	}
	// The stream context is normally canceled by the time the websocket ends,
	// so restore with a fresh deadline.
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := client.RestoreAutoLock(ctx, lease); err != nil {
		slog.Debug("vphone auto-lock restore failed", "udid", udid, "error", err)
	}
}

// vphoneScreenshotStream serves the websocket screen stream by capturing
// screenshots back to back. vphoned has no video server on the machine socket;
// a tight capture loop hits roughly 30 fps, where the previous 300 ms ticker
// felt laggy. Identical frames are skipped, which keeps an idle screen cheap.
func vphoneScreenshotStream(ctx context.Context, udid string, conn *websocket.Conn) error {
	client, err := vphoneClient(udid)
	if err != nil {
		return err
	}
	autoLockCtx, autoLockCancel := context.WithTimeout(ctx, 5*time.Second)
	autoLockDisabled, releaseAutoLock := vphoneHoldAutoLockNever(autoLockCtx, udid, client)
	autoLockCancel()
	defer releaseAutoLock()
	if !autoLockDisabled && ctx.Err() == nil {
		slog.Debug("vphone auto-lock unavailable", "udid", udid)
	}
	// A vphone guest auto-locks and turns its display off when idle, and an
	// off display captures as a pure black frame. Wake it when the live view
	// opens, and again later only when Auto-Lock Never could not be set.
	wakeCtx, wakeCancel := context.WithTimeout(ctx, 15*time.Second)
	if err := client.Wake(wakeCtx); err != nil && ctx.Err() == nil {
		slog.Debug("vphone wake failed", "udid", udid, "error", err)
	}
	wakeCancel()

	var lastFrame []byte
	var nextWakeCheck time.Time
	if !autoLockDisabled {
		nextWakeCheck = time.Now().Add(vphoneStreamWakeInterval)
	}
	for {
		if err := ctx.Err(); err != nil {
			return nil
		}
		frameStart := time.Now()
		frameCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
		if !nextWakeCheck.IsZero() && !frameStart.Before(nextWakeCheck) {
			nextWakeCheck = frameStart.Add(vphoneStreamWakeInterval)
			// An off display captures as pure black, so re-wake before the
			// frame. A failed check must not kill the stream; the next
			// interval retries while frames keep flowing.
			if _, _, err := vphoneAwakeScreen(frameCtx, client); err != nil {
				slog.Debug("vphone stream wake check failed", "udid", udid, "error", err)
			}
		}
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
// after idle look like it did nothing. It is a variable so tests can shrink it.
var vphoneWakeSettleDelay = 400 * time.Millisecond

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

func vphoneLongPress(udid string, x, y, durationMs int) error {
	if durationMs <= 0 {
		durationMs = 1000
	}
	return withVPhoneClient(udid, func(ctx context.Context, client *VPhoneClient) error {
		screen, woke, err := vphoneAwakeScreen(ctx, client)
		if err != nil {
			return err
		}
		if err := vphoneSettleAfterWake(ctx, woke); err != nil {
			return err
		}
		if screen.Width <= 0 || screen.Height <= 0 {
			return errors.New("vphone screen size is unavailable")
		}
		nx := float64(x) / float64(screen.Width)
		ny := float64(y) / float64(screen.Height)
		if nx < 0 {
			nx = 0
		} else if nx > 1 {
			nx = 1
		}
		if ny < 0 {
			ny = 0
		} else if ny > 1 {
			ny = 1
		}
		if err := client.Touch(ctx, VPhoneTouchDown, nx, ny); err != nil {
			return err
		}
		timer := time.NewTimer(time.Duration(durationMs) * time.Millisecond)
		defer timer.Stop()
		select {
		case <-timer.C:
		case <-ctx.Done():
			_ = client.Touch(context.Background(), VPhoneTouchUp, nx, ny)
			return ctx.Err()
		}
		return client.Touch(ctx, VPhoneTouchUp, nx, ny)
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

// vphoneStreamTouch injects one live touch phase received over the screen
// websocket. Only the down phase checks and wakes the guest: the live stream's
// periodic wake check can lag behind an auto-lock, and a down sent to a locked
// or off display is silently dropped. Move and up skip the screen query so the
// pointer stays in step with the user's finger.
func vphoneStreamTouch(ctx context.Context, udid string, phase VPhoneTouchPhase, x, y float64) error {
	client, err := vphoneClient(udid)
	if err != nil {
		return err
	}
	callCtx, cancel := context.WithTimeout(ctx, vphoneRPCTimeout)
	defer cancel()
	if phase == VPhoneTouchDown {
		_, woke, err := vphoneAwakeScreen(callCtx, client)
		if err != nil {
			return err
		}
		if err := vphoneSettleAfterWake(callCtx, woke); err != nil {
			return err
		}
	}
	return client.Touch(callCtx, phase, x, y)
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

// vphonePressKey wakes the guest before keyboard keys: key events sent to an
// off display are silently dropped. Hardware buttons (home, power, volume) go
// through as they are: power wakes the screen itself, and pressing home or
// volume on a dark screen either wakes the guest or is a no-op, so there is
// nothing to type into.
func vphonePressKey(udid string, keyName core.KeyName, metaState core.MetaState) error {
	isHardware := func() bool {
		if _, ok := vphoneHIDButtons[keyName]; ok {
			return true
		}
		_, ok := vphoneVolumeButtons[keyName]
		return ok
	}
	return withVPhoneClient(udid, func(ctx context.Context, client *VPhoneClient) error {
		if isHardware() {
			return client.PressKey(ctx, keyName, metaState)
		}
		_, woke, err := vphoneAwakeScreen(ctx, client)
		if err != nil {
			return err
		}
		if err := vphoneSettleAfterWake(ctx, woke); err != nil {
			return err
		}
		return client.PressKey(ctx, keyName, metaState)
	})
}

func vphoneSetLocation(udid string, location core.DeviceLocation) error {
	return withVPhoneClient(udid, func(ctx context.Context, client *VPhoneClient) error {
		return client.SetLocation(ctx, location)
	})
}

func vphoneClearLocation(udid string) error {
	return withVPhoneClient(udid, func(ctx context.Context, client *VPhoneClient) error {
		return client.ClearLocation(ctx)
	})
}

func vphoneOpenURL(udid, rawURL string) error {
	return withVPhoneClient(udid, func(ctx context.Context, client *VPhoneClient) error {
		return client.OpenURL(ctx, rawURL)
	})
}

func vphoneReadClipboard(udid string) (core.ClipboardContent, error) {
	var content core.ClipboardContent
	err := withVPhoneClient(udid, func(ctx context.Context, client *VPhoneClient) error {
		text, err := client.Clipboard(ctx)
		if err != nil {
			return err
		}
		content = core.ClipboardContent{Kind: core.ClipboardKindText, Text: text}
		return nil
	})
	return content, err
}

func vphoneWriteClipboard(udid string, content core.ClipboardContent) error {
	if content.Kind == core.ClipboardKindImage {
		return core.ErrClipboardImageUnsupported
	}
	if content.Kind != core.ClipboardKindText {
		return fmt.Errorf("unsupported clipboard kind %q", content.Kind)
	}
	return withVPhoneClient(udid, func(ctx context.Context, client *VPhoneClient) error {
		return client.SetClipboard(ctx, content.Text)
	})
}

// vphoneListApps returns the installed apps of a vphone machine.
func vphoneListApps(udid string, scope core.AppScope) ([]vphoneApp, error) {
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

// vphoneUninstallApp uninstalls an app by bundle id.
func vphoneUninstallApp(udid, bundleID string) error {
	return withVPhoneClient(udid, func(ctx context.Context, client *VPhoneClient) error {
		return client.UninstallApp(ctx, bundleID)
	})
}

// vphoneCurrentApp returns the frontmost app.
func vphoneCurrentApp(udid string) (core.CurrentApp, error) {
	var current core.CurrentApp
	err := withVPhoneClient(udid, func(ctx context.Context, client *VPhoneClient) error {
		app, err := client.ForegroundApp(ctx)
		if err != nil {
			return err
		}
		current = core.CurrentApp{AppID: app.BundleID}
		return nil
	})
	return current, err
}

// vphoneInstallAppWithProgress uploads and installs one IPA while reporting
// upload byte progress. Signing a large bundle takes longer than interactive
// calls, so it uses the install deadline.
func vphoneInstallAppWithProgress(udid, localPath string, onProgress func(sent, total int64)) error {
	client, err := vphoneClient(udid)
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(context.Background(), core.AppInstallTimeout)
	defer cancel()
	return client.InstallAppWithProgress(ctx, localPath, onProgress)
}
