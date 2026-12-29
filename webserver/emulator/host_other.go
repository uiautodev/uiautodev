//go:build !darwin && !linux && !windows

package emulator

import "runtime"

func readHostResources() hostResources {
	return hostResources{
		logicalCPU:           runtime.NumCPU(),
		totalMemoryBytes:     unknownBytes,
		availableMemoryBytes: unknownBytes,
		diskFreeBytes:        unknownBytes,
	}
}
