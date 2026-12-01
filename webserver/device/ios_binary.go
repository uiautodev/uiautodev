package device

import (
	"fmt"
	"sync"

	"github.com/uiautodev/uiautodev/webserver/utils"
)

// iosRemoteVersion identifies the hosted ios helper archives. It is part of the
// cache path, so refreshing binaries/ios requires bumping it to make existing
// installs fetch the new build.
const iosRemoteVersion = "2025.10.20"

var (
	iosBinaryMu   sync.Mutex
	iosBinaryPath string
)

// IOSPath returns the path to the ios helper. The desktop app ships it, so only
// server builds download it lazily into the cache directory.
func IOSPath() (string, error) {
	iosBinaryMu.Lock()
	defer iosBinaryMu.Unlock()

	if iosBinaryPath != "" && utils.IsExists(iosBinaryPath) {
		return iosBinaryPath, nil
	}
	p, err := helperPath("ios", iosRemoteVersion, iosArchiveName)
	if err != nil {
		return "", err
	}
	iosBinaryPath = p
	return p, nil
}

// iosArchiveName returns the hosted archive for the given platform.
func iosArchiveName(goos, goarch string) (string, error) {
	switch goos {
	case "darwin":
		return "ios-darwin.zip", nil
	case "windows":
		if goarch == "amd64" {
			return "ios-windows-amd64.zip", nil
		}
	}
	return "", fmt.Errorf("no prebuilt ios helper for %s/%s", goos, goarch)
}
