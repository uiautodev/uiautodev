package harmony

import (
	"context"
	"fmt"
	"log/slog"
	"os/exec"

	helper "github.com/uiautodev/uiautodev/webserver/device/internal/helper"
	"github.com/uiautodev/uiautodev/webserver/utils"
)

// hdcRemoteVersion identifies the hosted hdc archives. It is part of the cache
// path, so refreshing binaries/hdc requires bumping it to make existing
// installs fetch the new build.
const hdcRemoteVersion = "3.1.0b"

// hdcArchiveSHA256 pins the hosted archives. Keep it in sync with hdcRemoteVersion
// and with the files under scripts/download-binaries.sh.
var hdcArchiveSHA256 = map[string]string{
	"hdc-darwin-arm64.zip":  "be8538ac2f4982afb73517a0d2695916548df23db1fb8b75fa01385699deadcb",
	"hdc-darwin-amd64.zip":  "aac3ac6c735f3b26fb324f70f3835f91f1619306d9167c543520800b707d0df4",
	"hdc-windows-amd64.zip": "9b24e90859062e9f0d4231785a70dcb9ddf0798da061278b52b2ed510d4335a3",
}

var hdcHelper = helper.NewResolver(helper.Spec{
	Name:        "hdc",
	Version:     hdcRemoteVersion,
	ArchiveName: hdcArchiveName,
	SHA256:      hdcArchiveSHA256,
})

// HDCPath returns the path to the hdc executable. An hdc already installed on
// the machine (on PATH) is preferred so it matches the user's SDK and any
// running hdc server. Otherwise the bundled helper is downloaded on first use
// and cached.
func HDCPath() string {
	if p, err := exec.LookPath("hdc"); err == nil {
		return p
	}
	p, err := hdcHelper.Resolve(context.Background())
	if err != nil {
		// The resolver already logs the failed attempt; keep the per-call
		// fallback quiet so a device list does not repeat the warning.
		slog.Debug("hdc: falling back to PATH lookup", "error", err)
		return utils.FindBinary("hdc")
	}
	return p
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
