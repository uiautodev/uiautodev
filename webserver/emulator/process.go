package emulator

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/uiautodev/uiautodev/webserver/utils"
)

// runCommandHook runs a short-lived tool command and returns its stdout.
// Tests replace it to simulate adb / avdmanager.
var runCommandHook = defaultRunCommand

// startProcessHook starts a detached background process and returns a wait
// function that resolves when the process exits. Tests replace it to inspect
// the emulator argv without spawning qemu.
var startProcessHook = defaultStartProcess

// isBatchScript reports whether path is a Windows batch file. cmd.exe is
// required to launch .bat/.cmd files; CreateProcess cannot execute them
// directly.
func isBatchScript(path string) bool {
	switch strings.ToLower(filepath.Ext(path)) {
	case ".bat", ".cmd":
		return true
	default:
		return false
	}
}

// commandFor wraps Windows batch files in cmd.exe /C so avdmanager.bat works
// on Windows while keeping argv-based execution everywhere else.
func commandFor(name string, args []string) (string, []string) {
	if goos != "windows" || !isBatchScript(name) {
		return name, args
	}
	comspec := strings.TrimSpace(getenv("COMSPEC"))
	if comspec == "" {
		comspec = "cmd.exe"
	}
	wrapped := make([]string, 0, len(args)+3)
	wrapped = append(wrapped, "/D", "/C", name)
	wrapped = append(wrapped, args...)
	return comspec, wrapped
}

func defaultRunCommand(ctx context.Context, name string, args []string, env []string, stdin string) ([]byte, error) {
	executable, argv := commandFor(name, args)
	cmd := exec.CommandContext(ctx, executable, argv...)
	if len(env) > 0 {
		cmd.Env = env
	}
	if stdin != "" {
		cmd.Stdin = strings.NewReader(stdin)
	}
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		detail := strings.TrimSpace(stderr.String())
		if detail == "" {
			detail = strings.TrimSpace(stdout.String())
		}
		if detail != "" {
			return stdout.Bytes(), fmt.Errorf("%s %s: %w: %s", filepath.Base(name), strings.Join(args, " "), err, detail)
		}
		return stdout.Bytes(), fmt.Errorf("%s %s: %w", filepath.Base(name), strings.Join(args, " "), err)
	}
	return stdout.Bytes(), nil
}

func defaultStartProcess(cmd *exec.Cmd) (func() error, error) {
	if err := utils.StartBackgroundProcess(cmd); err != nil {
		return nil, err
	}
	return cmd.Wait, nil
}

type trackedProcess struct {
	cmd     *exec.Cmd
	done    chan struct{}
	exitErr error
	logPath string
	logTail string
}

var (
	trackedMu sync.Mutex
	tracked   = map[string]*trackedProcess{} // AVD name -> process started by this server
)

func trackProcess(avd string, cmd *exec.Cmd, wait func() error, logPath string) *trackedProcess {
	entry := &trackedProcess{cmd: cmd, done: make(chan struct{}), logPath: logPath}
	trackedMu.Lock()
	tracked[avd] = entry
	trackedMu.Unlock()
	go func() {
		err := wait()
		tail := ""
		if logPath != "" {
			tail = readLogTail(logPath, 4096)
			if err != nil {
				slog.Error("emulator process exited with error", "avd", avd, "error", err, "log", logPath)
			} else {
				_ = os.Remove(logPath)
			}
		}
		entry.exitErr = err
		entry.logTail = tail
		close(entry.done)
		trackedMu.Lock()
		if tracked[avd] == entry {
			delete(tracked, avd)
		}
		trackedMu.Unlock()
	}()
	return entry
}

func readLogTail(path string, maxBytes int64) string {
	file, err := os.Open(path)
	if err != nil {
		return ""
	}
	defer file.Close()
	if info, err := file.Stat(); err == nil && info.Size() > maxBytes {
		if _, err := file.Seek(-maxBytes, io.SeekEnd); err != nil {
			return ""
		}
	}
	data, err := io.ReadAll(io.LimitReader(file, maxBytes))
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(data))
}

// avdOpLocks serializes start/stop/delete for one AVD so concurrent API calls
// cannot launch duplicate instances or race the process bookkeeping.
var avdOpLocks = struct {
	sync.Mutex
	locks map[string]*sync.Mutex
}{locks: map[string]*sync.Mutex{}}

func lockAVDOperation(name string) func() {
	avdOpLocks.Lock()
	mu := avdOpLocks.locks[name]
	if mu == nil {
		mu = &sync.Mutex{}
		avdOpLocks.locks[name] = mu
	}
	avdOpLocks.Unlock()
	mu.Lock()
	return mu.Unlock
}

func trackedAlive(avd string) (*trackedProcess, bool) {
	trackedMu.Lock()
	entry := tracked[avd]
	trackedMu.Unlock()
	if entry == nil {
		return nil, false
	}
	select {
	case <-entry.done:
		return nil, false
	default:
		return entry, true
	}
}

// resetTrackedProcessesForTest clears started-process state between tests.
func resetTrackedProcessesForTest() {
	trackedMu.Lock()
	tracked = map[string]*trackedProcess{}
	trackedMu.Unlock()
}

func waitTrackedExit(entry *trackedProcess, timeout time.Duration) bool {
	if entry == nil {
		return true
	}
	select {
	case <-entry.done:
		return true
	case <-time.After(timeout):
		return false
	}
}
