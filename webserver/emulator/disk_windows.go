//go:build windows

package emulator

import "golang.org/x/sys/windows"

func vphoneDiskFreeBytes(path string) (uint64, bool) {
	ptr, err := windows.UTF16PtrFromString(path)
	if err != nil {
		return 0, false
	}
	var freeAvail, total, totalFree uint64
	if err := windows.GetDiskFreeSpaceEx(ptr, &freeAvail, &total, &totalFree); err != nil {
		return 0, false
	}
	return freeAvail, true
}
