package device

import (
	"context"

	"github.com/uiautodev/uiautodev/webserver/device/internal/core"
)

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

// OpenURLContextDevice is implemented by open-url devices that honor a caller
// context.
type OpenURLContextDevice interface {
	OpenURLContext(ctx context.Context, rawURL string) error
}

// OpenURLContext opens rawURL, passing ctx to devices that support it.
func OpenURLContext(ctx context.Context, opener OpenURLDevice, rawURL string) error {
	if d, ok := opener.(OpenURLContextDevice); ok {
		return d.OpenURLContext(ctx, rawURL)
	}
	if err := ctxErr(ctx); err != nil {
		return err
	}
	return opener.OpenURL(rawURL)
}
