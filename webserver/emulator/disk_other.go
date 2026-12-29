//go:build !darwin && !linux && !windows

package emulator

func vphoneDiskFreeBytes(path string) (uint64, bool) {
	return 0, false
}
