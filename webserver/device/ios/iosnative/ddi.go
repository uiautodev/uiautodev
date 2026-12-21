package iosnative

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"sync"
	"time"

	"github.com/danielpaulus/go-ios/ios"
	"github.com/danielpaulus/go-ios/ios/imagemounter"
	"github.com/uiautodev/uiautodev/webserver/device/ios/iosddi"
)

// ddiCryptexService is the RemoteXPC service of cryptexd. It ships with iOS
// 17.4+ itself, so an iOS 27 device without a mounted DDI still advertises
// it — which is what makes an automatic install possible.
const ddiCryptexService = "com.apple.security.cryptexd.remote"

// ddiCryptexIdentifier is the bundle identifier cryptexd reports for the
// Developer Disk Image cryptex.
const ddiCryptexIdentifier = "com.apple.MobileAsset.DDI"

// ddiInstallTimeout bounds one automatic install, including the tunnel,
// download, Apple TSS request and cryptexd upload. A device that stops
// responding must not hold the native client locks forever.
var ddiInstallTimeout = 10 * time.Minute

// ddiRetryInterval is how long a failed automatic install is remembered.
// Without it every tap would re-attempt a multi-minute download on a device
// that cannot be fixed that way (Developer Mode off, Apple TSS unreachable).
const ddiRetryInterval = 5 * time.Minute

// ddiCryptexMounter is the surface of go-ios's CryptexDeveloperDiskImageMounter
// the automatic install uses. Narrow on purpose: tests fake it instead of
// talking to a device.
type ddiCryptexMounter interface {
	ListCryptexes() ([]imagemounter.RemoteCryptex, error)
	MountImage(imagePath string) error
	UnmountImage() error
	Close() error
}

// Hooks tests replace. They are variables so tests can stub the tunnel, the
// device lookup, the asset cache and the installer itself.
var (
	ddiEnsureTunnel      = func(udid string) error { return EnsureTunnel(udid) }
	ddiGetDevice         = func(udid string) (ios.DeviceEntry, error) { return GetDeviceWithRsd(udid) }
	ddiRestoreDir        = iosddi.RestoreDir
	ddiCryptexVersion    = imagemounter.CryptexImageVersion
	ddiNewCryptexMounter = func(device ios.DeviceEntry) (ddiCryptexMounter, error) {
		return imagemounter.NewCryptexDeveloperDiskImageMounter(device)
	}
)

// ErrDDIIneligible reports that this device cannot receive the automatic DDI
// install at all, so callers must not count the attempt as retryable.
var ErrDDIIneligible = errors.New("device is not eligible for an automatic Cryptex1 DDI install")

// errDDITransient marks failures that are not a reproducible device-side
// install rejection: tunnel hiccups, RSD lookup errors, download failures and
// timeouts. These must be retryable immediately rather than hidden behind the
// backoff that protects the device from repeated installs.
var errDDITransient = errors.New("transient DDI install failure")

func ddiTransient(err error) error {
	if err == nil {
		return nil
	}
	return fmt.Errorf("%w: %w", errDDITransient, err)
}

// ddiCallWithContext runs an operation that go-ios does not accept a context
// for and returns when it finishes or the install deadline expires.
func ddiCallWithContext[T any](ctx context.Context, op string, fn func() (T, error)) (T, error) {
	var zero T
	if err := ctx.Err(); err != nil {
		return zero, fmt.Errorf("%s: %w", op, err)
	}
	type result struct {
		value T
		err   error
	}
	done := make(chan result, 1)
	go func() {
		value, err := fn()
		done <- result{value: value, err: err}
	}()
	select {
	case res := <-done:
		return res.value, res.err
	case <-ctx.Done():
		return zero, fmt.Errorf("%s timed out: %w", op, ctx.Err())
	}
}

func ddiRunWithContext(ctx context.Context, op string, fn func() error) error {
	_, err := ddiCallWithContext(ctx, op, func() (struct{}, error) {
		return struct{}{}, fn()
	})
	return err
}

var (
	ddiMu             sync.Mutex
	ddiAttempts       = map[string]time.Time{}
	ddiFailureReasons = map[string]error{}
	ddiInstalls       = map[string]*ddiInstallCall{}
)

type ddiInstallCall struct {
	done chan struct{}
	err  error
}

// MissingNativeServices returns the RSD developer services this device's
// handshake does not advertise. An empty slice means every native control
// service is present. The services live in the Developer Disk Image, so a
// non-empty list on an iOS 27 device is the signal to install one.
func MissingNativeServices(device ios.DeviceEntry) []string {
	var missing []string
	for _, service := range nativeRequiredServices() {
		if device.Rsd == nil || device.Rsd.GetPort(service) <= 0 {
			missing = append(missing, service)
		}
	}
	return missing
}

// nativeRequiredServices lists what ensureDeviceLocked demands before the
// native control client is usable. Keep both in sync.
func nativeRequiredServices() []string {
	return []string{
		nativeAXServiceName,
		nativeAppServiceName,
		nativeDisplayServiceName,
		nativePasteboardService,
		nativeUniversalHIDName,
		nativeIndigoHIDName,
	}
}

// ddiRecentlyFailed reports whether the last automatic install for udid
// failed within ddiRetryInterval.
func ddiRecentlyFailed(udid string) bool {
	ddiMu.Lock()
	defer ddiMu.Unlock()
	return ddiRecentlyFailedLocked(udid)
}

func ddiRecentlyFailedLocked(udid string) bool {
	until, ok := ddiAttempts[udid]
	return ok && time.Now().Before(until)
}

// EnsureDDI installs the pinned Cryptex1 Developer Disk Image on an iOS 27+
// device whose RSD handshake is missing native control services. A device
// that already advertises every service returns nil without contacting
// cryptexd. The device must advertise cryptexd — the service that receives
// the install — and the userspace tunnel must be reachable. A device that
// already reports an installed DDI cryptex short-circuits without contacting
// Apple's signing server. Failures are remembered for ddiRetryInterval so a
// broken device does not pay a multi-minute attempt on every request; an
// ineligible device (no cryptexd service) is not counted, so fixing it takes
// effect at once. Concurrent calls for the same device share one attempt.
//
// There is deliberately no WebDriverAgent fallback: iOS 27+ devices are
// native-control only by design, and a failed install must surface its
// reason instead of switching automation stacks.
func EnsureDDI(udid string) error {
	ddiMu.Lock()
	if call, ok := ddiInstalls[udid]; ok {
		ddiMu.Unlock()
		<-call.done
		return call.err
	}
	if ddiRecentlyFailedLocked(udid) {
		reason := ddiFailureReasons[udid]
		ddiMu.Unlock()
		if reason != nil {
			return fmt.Errorf("Cryptex1 DDI install for %s failed recently (%v); retrying in %s", udid, reason, ddiRetryInterval)
		}
		return fmt.Errorf("Cryptex1 DDI install for %s failed recently; retrying in %s", udid, ddiRetryInterval)
	}
	call := &ddiInstallCall{done: make(chan struct{})}
	ddiInstalls[udid] = call
	ddiMu.Unlock()

	err := ensureDDIOnce(udid)

	ddiMu.Lock()
	if err != nil {
		if !errors.Is(err, ErrDDIIneligible) && !errors.Is(err, errDDITransient) {
			ddiAttempts[udid] = time.Now().Add(ddiRetryInterval)
			ddiFailureReasons[udid] = err
		}
	} else {
		delete(ddiAttempts, udid)
		delete(ddiFailureReasons, udid)
	}
	call.err = err
	delete(ddiInstalls, udid)
	close(call.done)
	ddiMu.Unlock()
	return err
}

// ensureDDIOnce runs one install attempt, bounded by ddiInstallTimeout.
func ensureDDIOnce(udid string) error {
	ctx, cancel := context.WithTimeout(context.Background(), ddiInstallTimeout)
	defer cancel()

	if err := ddiRunWithContext(ctx, "EnsureTunnel", func() error { return ddiEnsureTunnel(udid) }); err != nil {
		return ddiTransient(fmt.Errorf("DDI install needs the userspace tunnel: %w", err))
	}
	device, err := ddiCallWithContext(ctx, "GetDeviceWithRsd", func() (ios.DeviceEntry, error) { return ddiGetDevice(udid) })
	if err != nil {
		return ddiTransient(fmt.Errorf("DDI install could not resolve the device over RSD: %w", err))
	}
	if len(MissingNativeServices(device)) == 0 {
		// The trigger is a handshake without the DDI services; a complete
		// device must not touch cryptexd even if someone calls EnsureDDI.
		return nil
	}
	if device.Rsd == nil || device.Rsd.GetPort(ddiCryptexService) <= 0 {
		return fmt.Errorf("%w: %s does not advertise %s", ErrDDIIneligible, udid, ddiCryptexService)
	}

	mounter, err := ddiCallWithContext(ctx, "NewCryptexMounter", func() (ddiCryptexMounter, error) {
		return ddiNewCryptexMounter(device)
	})
	if err != nil {
		return ddiTransient(fmt.Errorf("DDI install could not reach cryptexd: %w", err))
	}
	defer mounter.Close()

	restoreDir, err := ddiRestoreDir(ctx)
	if err != nil {
		return ddiTransient(fmt.Errorf("DDI install could not fetch the pinned Cryptex1 assets: %w", err))
	}

	installed, err := ddiCallWithContext(ctx, "ListCryptexes", mounter.ListCryptexes)
	if err == nil {
		for _, cryptex := range installed {
			if cryptex.Identifier != ddiCryptexIdentifier {
				continue
			}
			want, err := ddiCryptexVersion(restoreDir)
			if err != nil {
				return ddiTransient(fmt.Errorf("DDI install could not read the cached Cryptex1 version: %w", err))
			}
			if cryptex.Version == want.Version {
				slog.Info("Developer Disk Image cryptex already installed", "device", udid, "version", cryptex.Version)
				return nil
			}
			// The device already has a DDI cryptex, but the missing RSD
			// services prove it is not the one this iOS build needs. Replace
			// it with the pinned version instead of skipping forever.
			slog.Info("upgrading Cryptex1 Developer Disk Image", "device", udid, "installed", cryptex.Version, "want", want.Version)
			if err := ddiRunWithContext(ctx, "UnmountImage", mounter.UnmountImage); err != nil {
				if ctx.Err() != nil {
					return ddiTransient(fmt.Errorf("could not remove the old Developer Disk Image cryptex for %s: %w", udid, err))
				}
				return fmt.Errorf("could not remove the old Developer Disk Image cryptex for %s: %w", udid, err)
			}
			break
		}
	} else if ctx.Err() != nil {
		return ddiTransient(fmt.Errorf("DDI install timed out listing installed cryptexes: %w", err))
	} else {
		slog.Debug("listing installed cryptexes failed; installing anyway", "device", udid, "error", err)
	}

	slog.Info("installing Cryptex1 Developer Disk Image", "device", udid, "restoreDir", restoreDir)
	start := time.Now()
	if err := ddiRunWithContext(ctx, "MountImage", func() error { return mounter.MountImage(restoreDir) }); err != nil {
		if ctx.Err() != nil {
			return ddiTransient(fmt.Errorf("cryptexd install timed out for %s: %w", udid, err))
		}
		return fmt.Errorf("cryptexd install failed for %s: %w", udid, err)
	}
	slog.Info("Cryptex1 Developer Disk Image installed", "device", udid, "took", time.Since(start).Round(time.Second))
	return nil
}

// ddiInstallHint describes what the automatic install needs, appended to
// native control errors on devices missing DDI services.
func ddiInstallHint(missing []string) string {
	return fmt.Sprintf(
		"missing Developer Disk Image services (%s); enable Developer Mode on the device and make sure the host can reach %s and gs.apple.com — the DDI is downloaded, signed by Apple and installed through cryptexd automatically, with no WebDriverAgent fallback",
		strings.Join(missing, ", "), ddiCryptexService,
	)
}
