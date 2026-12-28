package android

import (
	"context"
	"fmt"
	"strings"

	"github.com/uiautodev/uiautodev/webserver/device/internal/core"
	"github.com/uiautodev/uiautodev/webserver/utils"
)

const openURLTimeoutMs = 10000

// androidOpenURLCommand builds the VIEW intent that opens rawURL.
func androidOpenURLCommand(rawURL string) string {
	return utils.ShellJoin([]string{
		"am", "start",
		"-a", "android.intent.action.VIEW",
		"-d", rawURL,
	})
}

// runOpenURLShell is a seam so tests can observe the command without a device.
var runOpenURLShell = func(d *AndroidDevice, command string) (string, error) {
	return d.runShellContext(context.Background(), command, openURLTimeoutMs)
}

// runOpenURLShellContext is the context-aware equivalent of runOpenURLShell.
var runOpenURLShellContext = func(ctx context.Context, d *AndroidDevice, command string) (string, error) {
	return d.runShellContext(ctx, command, openURLTimeoutMs)
}

// OpenURL opens rawURL in the device's default browser.
func (d *AndroidDevice) OpenURL(rawURL string) error {
	return d.openURL(rawURL, runOpenURLShell)
}

// OpenURLContext opens rawURL in the device's default browser, bounded by ctx.
func (d *AndroidDevice) OpenURLContext(ctx context.Context, rawURL string) error {
	return d.openURL(rawURL, func(d *AndroidDevice, command string) (string, error) {
		return runOpenURLShellContext(ctx, d, command)
	})
}

func (d *AndroidDevice) openURL(rawURL string, runShell func(*AndroidDevice, string) (string, error)) error {
	rawURL = strings.TrimSpace(rawURL)
	if err := core.ValidateOpenURL(rawURL); err != nil {
		return err
	}
	output, err := runShell(d, androidOpenURLCommand(rawURL))
	if err != nil {
		return err
	}
	// am start exits successfully even when no activity handles the intent, so
	// the command output is the only failure signal.
	if failure := core.AndroidOpenURLFailure(output); failure != "" {
		return fmt.Errorf("failed to open url: %s", failure)
	}
	return nil
}
