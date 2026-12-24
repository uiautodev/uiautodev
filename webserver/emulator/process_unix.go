//go:build !windows

package emulator

import (
	"os"
	"syscall"
)

// killProcessTree terminates the emulator launcher and the qemu process it
// spawned. StartBackgroundProcess sets Setsid on Unix, so the launcher PID is
// the process group leader and a negative PID reaches its children too.
func killProcessTree(proc *os.Process) error {
	if proc == nil {
		return nil
	}
	if err := syscall.Kill(-proc.Pid, syscall.SIGKILL); err == nil {
		return nil
	}
	return proc.Kill()
}
