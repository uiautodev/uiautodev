//go:build windows

package emulator

import (
	"runtime"
	"syscall"
	"unsafe"

	"golang.org/x/sys/windows"
)

type memoryStatusEx struct {
	Length               uint32
	MemoryLoad           uint32
	TotalPhys            uint64
	AvailPhys            uint64
	TotalPageFile        uint64
	AvailPageFile        uint64
	TotalVirtual         uint64
	AvailVirtual         uint64
	AvailExtendedVirtual uint64
}

var procGlobalMemoryStatusEx = syscall.NewLazyDLL("kernel32.dll").NewProc("GlobalMemoryStatusEx")

func readHostResources() hostResources {
	res := hostResources{
		logicalCPU:           runtime.NumCPU(),
		totalMemoryBytes:     unknownBytes,
		availableMemoryBytes: unknownBytes,
		diskFreeBytes:        unknownBytes,
	}

	var status memoryStatusEx
	status.Length = uint32(unsafe.Sizeof(status))
	if ok, _, _ := procGlobalMemoryStatusEx.Call(uintptr(unsafe.Pointer(&status))); ok != 0 {
		res.totalMemoryBytes = status.TotalPhys
		res.availableMemoryBytes = status.AvailPhys
	}

	path, err := windows.UTF16PtrFromString(hostDiskPath())
	if err == nil {
		var freeAvail, total, totalFree uint64
		if err := windows.GetDiskFreeSpaceEx(path, &freeAvail, &total, &totalFree); err == nil {
			res.diskFreeBytes = freeAvail
		}
	}
	return res
}
