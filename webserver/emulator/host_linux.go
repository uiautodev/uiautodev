//go:build linux

package emulator

import (
	"os"
	"runtime"
	"strconv"
	"strings"

	"golang.org/x/sys/unix"
)

func readHostResources() hostResources {
	res := hostResources{
		logicalCPU:           runtime.NumCPU(),
		totalMemoryBytes:     unknownBytes,
		availableMemoryBytes: unknownBytes,
		diskFreeBytes:        unknownBytes,
	}

	if data, err := os.ReadFile("/proc/meminfo"); err == nil {
		info := map[string]uint64{}
		for _, line := range strings.Split(string(data), "\n") {
			key, value, ok := strings.Cut(line, ":")
			if !ok {
				continue
			}
			fields := strings.Fields(value)
			if len(fields) == 0 {
				continue
			}
			n, err := strconv.ParseUint(fields[0], 10, 64)
			if err != nil {
				continue
			}
			// meminfo values are in kB.
			info[strings.TrimSpace(key)] = n * 1024
		}
		if total := info["MemTotal"]; total > 0 {
			res.totalMemoryBytes = total
		}
		avail, ok := info["MemAvailable"]
		if !ok {
			avail = info["MemFree"] + info["Buffers"] + info["Cached"]
		}
		if res.totalMemoryBytes != unknownBytes {
			res.availableMemoryBytes = avail
		}
	}

	var st unix.Statfs_t
	if err := unix.Statfs(hostDiskPath(), &st); err == nil {
		res.diskFreeBytes = uint64(st.Bavail) * uint64(st.Bsize)
	}
	return res
}
