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

// SetLocationContext sets the emulator GPS location with `adb emu geo fix`,
// bounded by ctx.
func (d *AndroidDevice) SetLocationContext(ctx context.Context, location core.DeviceLocation) error {
	if !isAndroidEmulatorSerial(d.serial) {
		return core.ErrLocationUnsupported
	}
	ctx, cancel := context.WithTimeout(ctx, locationCommandTimeout)
	defer cancel()
	_, err := runAdbEmuCommand(ctx, d.serial, androidGeoFixArgs(location)...)
	return err
}

// ClearLocation reports that the emulator console has no command to clear a
// simulated location.
func (d *AndroidDevice) ClearLocation() error {
	return d.ClearLocationContext(context.Background())
}

// ClearLocationContext reports that the emulator console has no command to
// clear a simulated location.
func (d *AndroidDevice) ClearLocationContext(ctx context.Context) error {
	if !isAndroidEmulatorSerial(d.serial) {
		return core.ErrLocationUnsupported
	}
	return core.ErrLocationClearUnsupported
}
