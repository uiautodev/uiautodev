package android

import (
	"strings"
	"sync"

	"github.com/uiautodev/uiautodev/webserver/utils"
)

// shellUserID is the Android shell uid whose package (com.android.shell) is
// allowed to talk to the clipboard service. A root adb shell (uid 0) must drop
// to this uid for clipboard IPC, while content CLI stays at the original uid
// because uid 2000 is denied MediaStore access.
const shellUserID = "2000"

const shellProbeTimeoutMs = 2000

// shellUserStyle selects how to run a command as the Android shell user.
type shellUserStyle int

const (
	shellUserDisabled shellUserStyle = iota
	// shellUserOption uses `su 2000 -c <command>`, which Magisk and KernelSU
	// accept.
	shellUserOption
	// shellUserExplicitShell uses `su 2000 sh -c <command>`, which the AOSP su
	// implementation needs because it treats all arguments after the user as
	// the executable and its arguments.
	shellUserExplicitShell
)

// shellUserStyleCache keeps the probe result per device serial because
// AndroidDevice values are created per request.
var shellUserStyleCache = struct {
	sync.RWMutex
	styles map[string]shellUserStyle
}{styles: map[string]shellUserStyle{}}

func cachedShellUserStyle(serial string) (shellUserStyle, bool) {
	shellUserStyleCache.RLock()
	defer shellUserStyleCache.RUnlock()
	style, ok := shellUserStyleCache.styles[serial]
	return style, ok
}

func storeShellUserStyle(serial string, style shellUserStyle) {
	shellUserStyleCache.Lock()
	defer shellUserStyleCache.Unlock()
	shellUserStyleCache.styles[serial] = style
}

// clearShellUserStyleCache forgets all device probe results, e.g. after a
// device disconnects or reconnects and may have changed root state.
func clearShellUserStyleCache() {
	shellUserStyleCache.Lock()
	defer shellUserStyleCache.Unlock()
	shellUserStyleCache.styles = map[string]shellUserStyle{}
}

// shellUserCommand wraps command for the chosen su style.
func shellUserCommand(style shellUserStyle, command string) string {
	switch style {
	case shellUserOption:
		return utils.ShellJoin([]string{"su", shellUserID, "-c", command})
	case shellUserExplicitShell:
		return utils.ShellJoin([]string{"su", shellUserID, "sh", "-c", command})
	default:
		return command
	}
}

// runShell executes command through RunShell, or the test seam when set.
func (d *AndroidDevice) runShell(command string, timeoutMs int64) (string, error) {
	if d.shellRunner != nil {
		return d.shellRunner(command, timeoutMs)
	}
	return d.RunShell(command, timeoutMs)
}

// clipboardShellUserStyle reports how to drop from a root adb shell to uid
// 2000. Ordinary devices and root shells without a usable su stay disabled so
// the original command is kept.
func (d *AndroidDevice) clipboardShellUserStyle() shellUserStyle {
	if style, ok := cachedShellUserStyle(d.serial); ok {
		return style
	}
	style := d.detectShellUserStyle()
	storeShellUserStyle(d.serial, style)
	return style
}

func (d *AndroidDevice) detectShellUserStyle() shellUserStyle {
	uid, err := d.runShell("id -u", shellProbeTimeoutMs)
	if err != nil || strings.TrimSpace(uid) != "0" {
		return shellUserDisabled
	}
	suPath, err := d.runShell("command -v su 2>/dev/null", shellProbeTimeoutMs)
	if err != nil || strings.TrimSpace(suPath) == "" {
		return shellUserDisabled
	}
	// su flavors differ in how they accept a command, so probe which form
	// actually switches to uid 2000 before wrapping clipboard calls. A timeout
	// or transport error disables the wrapper instead of waiting for a second
	// probe; only a completed probe with the wrong output tries `sh -c`.
	output, err := d.runShell(shellUserCommand(shellUserOption, "id -u"), shellProbeTimeoutMs)
	if err != nil {
		return shellUserDisabled
	}
	if strings.TrimSpace(output) == shellUserID {
		return shellUserOption
	}
	output, err = d.runShell(shellUserCommand(shellUserExplicitShell, "id -u"), shellProbeTimeoutMs)
	if err == nil && strings.TrimSpace(output) == shellUserID {
		return shellUserExplicitShell
	}
	return shellUserDisabled
}

// runShellAsShellUser runs command as the shell user when the adb shell is
// root and su is available, otherwise it runs the original command.
func (d *AndroidDevice) runShellAsShellUser(command string, timeoutMs int64) (string, error) {
	if style := d.clipboardShellUserStyle(); style != shellUserDisabled {
		command = shellUserCommand(style, command)
	}
	return d.runShell(command, timeoutMs)
}
