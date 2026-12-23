package myt

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/uiautodev/uiautodev/webserver/device/internal/core"
)

// mytOpenURLCommand builds the shell command that opens rawURL on a MYT cloud
// phone.
func mytOpenURLCommand(rawURL string) string {
	return "am start -a android.intent.action.VIEW -d " + mytShellQuote(rawURL)
}

// runMYTOpenURL is a seam so tests can observe the command without a device.
var runMYTOpenURL = func(d *MYTDevice, command string) (string, int, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	return d.runRPAShell(ctx, command)
}

// OpenURL opens rawURL in the default browser of the cloud phone.
func (d *MYTDevice) OpenURL(rawURL string) error {
	rawURL = strings.TrimSpace(rawURL)
	if err := core.ValidateOpenURL(rawURL); err != nil {
		return err
	}
	output, code, err := runMYTOpenURL(d, mytOpenURLCommand(rawURL))
	if err != nil {
		return err
	}
	if code != 0 {
		return fmt.Errorf("failed to open url: %s", strings.TrimSpace(output))
	}
	if failure := core.AndroidOpenURLFailure(output); failure != "" {
		return fmt.Errorf("failed to open url: %s", failure)
	}
	return nil
}
