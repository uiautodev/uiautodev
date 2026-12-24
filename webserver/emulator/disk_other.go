//go:build !darwin

package emulator

func vphoneDiskFreeBytes(path string) (uint64, bool) {
	return 0, false
}
