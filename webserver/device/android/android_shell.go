package android

import (
	"context"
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

// shellUserStyleCache keeps one probe entry per device serial because
// AndroidDevice values are created per request. The per-entry once also
// deduplicates concurrent first requests for the same device.
type shellUserStyleEntry struct {
	once  sync.Once
	style shellUserStyle
}

var shellUserStyleCache = struct {
	sync.Mutex
	entries map[string]*shellUserStyleEntry
}{entries: map[string]*shellUserStyleEntry{}}

// clearShellUserStyleCache forgets all device probe results, e.g. after a
// device disconnects or reconnects and may have changed root state.
func clearShellUserStyleCache() {
	shellUserStyleCache.Lock()
	defer shellUserStyleCache.Unlock()
	shellUserStyleCache.entries = map[string]*shellUserStyleEntry{}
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
	return d.runShellContext(context.Background(), command, timeoutMs)
}

// runShellContext executes command through RunShellContext, or the test seam
// when set.
func (d *AndroidDevice) runShellContext(ctx context.Context, command string, timeoutMs int64) (string, error) {
	if err := ctx.Err(); err != nil {
		return "", err
	}
	if d.shellRunner != nil {
		return d.shellRunner(command, timeoutMs)
	}
	return d.RunShellContext(ctx, command, timeoutMs)
}

// clipboardShellUserStyle reports how to drop from a root adb shell to uid
// 2000. Ordinary devices and root shells without a usable su stay disabled so
// the original command is kept.
func (d *AndroidDevice) clipboardShellUserStyle() shellUserStyle {
	shellUserStyleCache.Lock()
	entry := shellUserStyleCache.entries[d.serial]
	if entry == nil {
		entry = &shellUserStyleEntry{}
		shellUserStyleCache.entries[d.serial] = entry
	}
	shellUserStyleCache.Unlock()
	entry.once.Do(func() {
		entry.style = d.detectShellUserStyle()
	})
	return entry.style
}

func (d *AndroidDevice) detectShellUserStyle() shellUserStyle {
	// Combine the uid and su lookup into one adb round trip; the first line
	// is always `id -u` and any following non-empty line is the su path.
	probe, err := d.runShell("id -u; command -v su 2>/dev/null", shellProbeTimeoutMs)
	if err != nil {
		return shellUserDisabled
	}
	lines := strings.Split(strings.TrimRight(probe, "\r\n"), "\n")
	if strings.TrimSpace(lines[0]) != "0" {
		return shellUserDisabled
	}
	hasSu := false
	for _, line := range lines[1:] {
		if strings.TrimSpace(line) != "" {
			hasSu = true
			break
		}
	}
	if !hasSu {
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
	return d.runShellAsShellUserContext(context.Background(), command, timeoutMs)
}

// runShellAsShellUserContext is runShellAsShellUser bounded by ctx.
func (d *AndroidDevice) runShellAsShellUserContext(ctx context.Context, command string, timeoutMs int64) (string, error) {
	if style := d.clipboardShellUserStyle(); style != shellUserDisabled {
		command = shellUserCommand(style, command)
	}
	return d.runShellContext(ctx, command, timeoutMs)
}
