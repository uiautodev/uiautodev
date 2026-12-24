//go:build darwin

package emulator

import (
	"os/exec"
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

	if total, err := unix.SysctlUint64("hw.memsize"); err == nil && total > 0 {
		res.totalMemoryBytes = total
	}
	if out, err := exec.Command("vm_stat").Output(); err == nil {
		if avail, ok := parseVMStatAvailable(string(out)); ok {
			if res.totalMemoryBytes != unknownBytes && avail > res.totalMemoryBytes {
				avail = res.totalMemoryBytes
			}
			res.availableMemoryBytes = avail
		}
	}

	var st unix.Statfs_t
	if err := unix.Statfs(hostDiskPath(), &st); err == nil {
		res.diskFreeBytes = uint64(st.Bavail) * uint64(st.Bsize)
	}
	return res
}

// parseVMStatAvailable sums the reclaimable macOS memory pages reported by
// vm_stat: free, inactive, speculative and purgeable pages.
func parseVMStatAvailable(output string) (uint64, bool) {
	pageSize := uint64(0)
	if _, after, ok := strings.Cut(output, "page size of "); ok {
		fields := strings.Fields(after)
		if len(fields) > 0 {
			if n, err := strconv.ParseUint(fields[0], 10, 64); err == nil {
				pageSize = n
			}
		}
	}
	if pageSize == 0 {
		if n, err := unix.SysctlUint64("hw.pagesize"); err == nil {
			pageSize = n
		}
	}
	if pageSize == 0 {
		return 0, false
	}

	var pages uint64
	found := false
	for _, line := range strings.Split(output, "\n") {
		key, value, ok := strings.Cut(line, ":")
		if !ok {
			continue
		}
		switch strings.TrimSpace(key) {
		case "Pages free", "Pages inactive", "Pages speculative", "Pages purgeable":
			value = strings.TrimSpace(strings.TrimSuffix(strings.TrimSpace(value), "."))
			n, err := strconv.ParseUint(value, 10, 64)
			if err != nil {
				continue
			}
			pages += n
			found = true
		}
	}
	if !found {
		return 0, false
	}
	return pages * pageSize, true
}
