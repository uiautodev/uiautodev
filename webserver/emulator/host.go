package emulator

import (
	"os"
	"path/filepath"
	"strings"
)

// unknownBytes marks a host metric that could not be read. It disables only
// that resource limit instead of making the capacity zero on unknown hosts.
const unknownBytes = ^uint64(0)

type hostResources struct {
	totalMemoryBytes     uint64
	availableMemoryBytes uint64
	logicalCPU           int
	diskFreeBytes        uint64
}

// hostResourcesHook is replaced in tests to keep capacity deterministic.
var hostResourcesHook = readHostResources

// hostDiskPath is the filesystem where AVDs and simulators live.
func hostDiskPath() string {
	candidates := make([]string, 0, 3)
	if avdDir := strings.TrimSpace(getenv("ANDROID_AVD_HOME")); avdDir != "" {
		candidates = append(candidates, avdDir)
	}
	if home, err := homeDir(); err == nil && home != "" {
		candidates = append(candidates, home)
	}
	candidates = append(candidates, ".")
	for _, candidate := range candidates {
		for path := candidate; ; {
			if _, err := os.Stat(path); err == nil {
				return path
			}
			parent := filepath.Dir(path)
			if parent == path {
				break
			}
			path = parent
		}
	}
	return "."
}
