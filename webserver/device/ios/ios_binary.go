package ios

import (
	"context"
	"fmt"

	helper "github.com/uiautodev/uiautodev/webserver/device/internal/helper"
)

// iosRemoteVersion identifies the hosted ios helper archives. It is part of the
// cache path, so refreshing binaries/ios requires bumping it to make existing
// installs fetch the new build.
const iosRemoteVersion = "2025.10.20"

// iosArchiveSHA256 pins the hosted archives. Keep it in sync with iosRemoteVersion
// and with the files under scripts/download-binaries.sh.
var iosArchiveSHA256 = map[string]string{
	"ios-darwin.zip":        "5ecbf369d0e1489b28239bf465dac8071793cc6d209061463dced58ed0402840",
	"ios-windows-amd64.zip": "8ccb8d52e2c37d2e329c7f56bf483a1aeab343b46695cde9b5e3a502d8504580",
}

var iosHelper = helper.NewResolver(helper.Spec{
	Name:        "ios",
	Version:     iosRemoteVersion,
	ArchiveName: iosArchiveName,
	SHA256:      iosArchiveSHA256,
})

// IOSPath returns the path to the ios helper. The desktop app ships it, so only
// server builds download it lazily into the cache directory. A failed download
// is retried after helperRetryInterval.
func IOSPath() (string, error) {
	return iosHelper.Resolve(context.Background())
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
