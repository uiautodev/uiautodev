package android

import (
	"context"
	"fmt"
	"log/slog"

	helper "github.com/uiautodev/uiautodev/webserver/device/internal/helper"
	"github.com/uiautodev/uiautodev/webserver/utils"
)

// adbRemoteVersion identifies the hosted adb archives. It is part of the cache
// path, so refreshing binaries/adb requires bumping it to make existing installs
// fetch the new build.
const adbRemoteVersion = "36.0.2"

// adbArchiveSHA256 pins the hosted archives. Keep it in sync with adbRemoteVersion
// and with the files under scripts/download-binaries.sh.
var adbArchiveSHA256 = map[string]string{
	"adb-darwin.zip":        "5bc9a83fd1ddc185ca7d3a3b49ed15f84c2c33f343436c419c74edfd2236e069",
	"adb-windows-amd64.zip": "3cb0293cae2940c2fe009f03750f315f5e5dc1d4e73424e9547324c244223c4c",
}

var adbHelper = helper.NewResolver(helper.Spec{
	Name:        "adb",
	Version:     adbRemoteVersion,
	ArchiveName: adbArchiveName,
	SHA256:      adbArchiveSHA256,
})

// AdbPath returns the path to the adb executable. The desktop app ships it, so
// only server builds download it lazily into the cache directory. A failed
// download falls back to PATH and is retried after helperRetryInterval.
func AdbPath() string {
	p, err := adbHelper.Resolve(context.Background())
	if err != nil {
		// The resolver already logs the failed attempt; keep the per-call
		// fallback quiet so a device list does not repeat the warning.
		slog.Debug("adb: falling back to PATH lookup", "error", err)
		return utils.FindBinary("adb")
	}
	return p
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
