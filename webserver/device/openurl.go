package device

import "github.com/uiautodev/uiautodev/webserver/device/internal/core"

var (
	ValidateOpenURL       = core.ValidateOpenURL
	ErrOpenURLUnsupported = core.ErrOpenURLUnsupported
)

// OpenURLDevice is implemented by devices that can open a URL: Android, MYT
// cloud phones, iOS simulators and vphone devices. It is also implemented by
// remote devices, which forward the request to the owning slave.
type OpenURLDevice interface {
	OpenURL(rawURL string) error
}
