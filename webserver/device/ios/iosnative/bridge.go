// Package iosnative implements the iOS 27+ "native control" surface that
// replaces WebDriverAgent: CoreDevice services for apps and display, the
// remoteAXService accessibility tree, HID touch/keyboard input, pasteboard,
// and the CoreDevice HEVC screen stream.
package iosnative

import (
	"github.com/danielpaulus/go-ios/ios"
)

// Bridge hooks into the parent device package. They are wired in
// device/ios_hooks.go at init time to avoid an import cycle in the other
// direction.
var (
	// EnsureTunnel starts the userspace tunnel for a device.
	EnsureTunnel func(udid string) error
	// GetDeviceWithRsd returns a device entry with RSD ports resolved.
	GetDeviceWithRsd func(udid string) (ios.DeviceEntry, error)
)
