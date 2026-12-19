package ios

import "github.com/uiautodev/uiautodev/webserver/device/ios/iosnative"

// Wire the iosnative package's bridge hooks to the device package's tunnel
// and device lookups. The native package cannot import this package (cycle),
// so the values are installed at init time.
func init() {
	iosnative.EnsureTunnel = EnsureIOSUserspaceTunnelForDevice
	iosnative.GetDeviceWithRsd = getDeviceWithRsdProvider
}
