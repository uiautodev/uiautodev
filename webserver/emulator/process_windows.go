//go:build windows

package emulator

import (
	"os"
	"os/exec"
	"strconv"
)

// killProcessTree asks taskkill to terminate the launcher and its child qemu
// processes, falling back to killing the launcher alone when taskkill fails.
func killProcessTree(proc *os.Process) error {
	if proc == nil {
		return nil
	}
	if err := exec.Command("taskkill", "/T", "/F", "/PID", strconv.Itoa(proc.Pid)).Run(); err == nil {
		return nil
	}
	return proc.Kill()
}
