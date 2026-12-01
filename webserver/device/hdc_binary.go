package device

import (
	"fmt"
	"log/slog"
	"sync"

	"github.com/uiautodev/uiautodev/webserver/utils"
)

// hdcRemoteVersion identifies the hosted hdc archives. It is part of the cache
// path, so refreshing binaries/hdc requires bumping it to make existing
// installs fetch the new build.
const hdcRemoteVersion = "3.1.0b"

var (
	hdcPathOnce sync.Once
	hdcPath     string
)

// HDCPath returns the path to the hdc executable. The helper is downloaded on
// first use and cached; when no archive exists for the platform or the download
// fails, the hdc found on PATH is used.
func HDCPath() string {
	hdcPathOnce.Do(func() {
		p, err := helperPath("hdc", hdcRemoteVersion, hdcArchiveName)
		if err != nil {
			slog.Warn("hdc: falling back to PATH lookup", "error", err)
			p = utils.FindBinary("hdc")
		}
		hdcPath = p
	})
	return hdcPath
}

// hdcArchiveName returns the hosted archive for the given platform.
func hdcArchiveName(goos, goarch string) (string, error) {
	switch goos + "/" + goarch {
	case "darwin/arm64":
		return "hdc-darwin-arm64.zip", nil
	case "darwin/amd64":
		return "hdc-darwin-amd64.zip", nil
	case "windows/amd64":
		return "hdc-windows-amd64.zip", nil
	default:
		return "", fmt.Errorf("no prebuilt hdc helper for %s/%s", goos, goarch)
	}
}
