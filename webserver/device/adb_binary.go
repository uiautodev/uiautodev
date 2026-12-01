package device

import (
	"fmt"
	"log/slog"
	"sync"

	"github.com/uiautodev/uiautodev/webserver/utils"
)

// adbRemoteVersion identifies the hosted adb archives. It is part of the cache
// path, so refreshing binaries/adb requires bumping it to make existing installs
// fetch the new build.
const adbRemoteVersion = "36.0.2"

var (
	adbOnce sync.Once
	adbPath string
)

// AdbPath returns the path to the adb executable. The desktop app ships it, so
// only server builds download it lazily into the cache directory.
func AdbPath() string {
	adbOnce.Do(func() {
		p, err := helperPath("adb", adbRemoteVersion, adbArchiveName)
		if err != nil {
			slog.Warn("adb: falling back to PATH lookup", "error", err)
			p = utils.FindBinary("adb")
		}
		adbPath = p
	})
	return adbPath
}

// adbArchiveName returns the hosted archive for the given platform. Linux is
// not hosted because distro packages are expected to provide adb.
func adbArchiveName(goos, goarch string) (string, error) {
	switch goos {
	case "darwin":
		return "adb-darwin.zip", nil
	case "windows":
		if goarch == "amd64" {
			return "adb-windows-amd64.zip", nil
		}
	}
	return "", fmt.Errorf("no prebuilt adb helper for %s/%s", goos, goarch)
}
