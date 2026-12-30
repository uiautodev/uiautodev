package android

import (
	"context"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/uiautodev/uiautodev/webserver/device/internal/core"
	"github.com/uiautodev/uiautodev/webserver/device/internal/executil"
)

const locationCommandTimeout = 10 * time.Second

// cloudphoneGPSFifoPath is the FIFO a Huawei CPH cloudphone reads GPS fixes
// from. Only the GPS fields are injected; the optional base-station and WiFi
// fields are left to the device.
const cloudphoneGPSFifoPath = "/data/gps/fifo"

// cloudphoneLocationPayload builds the colon-separated fix the CPH GPS FIFO
// expects, with longitude first as documented.
func cloudphoneLocationPayload(location core.DeviceLocation) string {
	parts := []string{
		"longitude=" + strconv.FormatFloat(location.Longitude, 'f', -1, 64),
		"latitude=" + strconv.FormatFloat(location.Latitude, 'f', -1, 64),
	}
	if location.Altitude != nil {
		parts = append(parts, "altitude="+strconv.FormatFloat(*location.Altitude, 'f', -1, 64))
	}
	return strings.Join(parts, ":")
}

// cloudphoneLocationCommand wraps the payload in the documented echo
// redirection so the fix reaches the CPH FIFO through adb shell.
func cloudphoneLocationCommand(location core.DeviceLocation) string {
	return fmt.Sprintf("echo %s > %s", androidSettingsArg(cloudphoneLocationPayload(location)), cloudphoneGPSFifoPath)
}

// isAndroidEmulatorSerial reports whether an adb serial belongs to an Android
// emulator whose console accepts `adb emu` commands.
func isAndroidEmulatorSerial(serial string) bool {
	return strings.HasPrefix(serial, "emulator-")
}

// IsEmulatorSerial reports whether an adb serial belongs to an Android
// emulator.
func IsEmulatorSerial(serial string) bool {
	return isAndroidEmulatorSerial(serial)
}

// androidGeoFixArgs builds the `adb emu` arguments for `geo fix`. The emulator
// takes longitude before latitude and an optional altitude.
func androidGeoFixArgs(location core.DeviceLocation) []string {
	args := []string{
		"geo", "fix",
		strconv.FormatFloat(location.Longitude, 'f', -1, 64),
		strconv.FormatFloat(location.Latitude, 'f', -1, 64),
	}
	if location.Altitude != nil {
		args = append(args, strconv.FormatFloat(*location.Altitude, 'f', -1, 64))
	}
	return args
}

// runAdbEmuCommand is a seam so tests can inspect the console command.
var runAdbEmuCommand = func(ctx context.Context, serial string, args ...string) (string, error) {
	adbArgs := append([]string{"-s", serial, "emu"}, args...)
	cmd := executil.NewCommandContext(ctx, AdbPath(), adbArgs...)
	output, err := cmd.CombinedOutput()
	if err != nil {
		return "", fmt.Errorf("adb emu %s failed: %w: %s", strings.Join(args, " "), err, strings.TrimSpace(string(output)))
	}
	return string(output), nil
}

// SetLocation sets the emulator GPS location with `adb emu geo fix`.
func (d *AndroidDevice) SetLocation(location core.DeviceLocation) error {
	return d.SetLocationContext(context.Background(), location)
}

// SetLocationContext sets the simulated GPS location, bounded by ctx. Emulators
// use `adb emu geo fix`; Huawei CPH cloudphones inject a fix into the CPH GPS
// FIFO.
func (d *AndroidDevice) SetLocationContext(ctx context.Context, location core.DeviceLocation) error {
	if err := location.Validate(); err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(ctx, locationCommandTimeout)
	defer cancel()
	if isAndroidEmulatorSerial(d.serial) {
		_, err := runAdbEmuCommand(ctx, d.serial, androidGeoFixArgs(location)...)
		return err
	}
	run := d.settingsRunnerContext(ctx)
	kind, err := d.deviceKind(run)
	if err != nil {
		return err
	}
	if kind != core.DeviceKindCloudphone {
		return core.ErrLocationUnsupported
	}
	_, err = run(cloudphoneLocationCommand(location))
	return err
}

// ClearLocation reports that the emulator console has no command to clear a
// simulated location.
func (d *AndroidDevice) ClearLocation() error {
	return d.ClearLocationContext(context.Background())
}

// ClearLocationContext reports that neither the emulator console nor the CPH
// GPS FIFO has a command to clear a simulated location.
func (d *AndroidDevice) ClearLocationContext(ctx context.Context) error {
	if isAndroidEmulatorSerial(d.serial) {
		return core.ErrLocationClearUnsupported
	}
	ctx, cancel := context.WithTimeout(ctx, locationCommandTimeout)
	defer cancel()
	kind, err := d.deviceKind(d.settingsRunnerContext(ctx))
	if err != nil {
		return err
	}
	if kind != core.DeviceKindCloudphone {
		return core.ErrLocationUnsupported
	}
	return core.ErrLocationClearUnsupported
}
