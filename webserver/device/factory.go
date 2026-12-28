package device

import (
	"github.com/uiautodev/uiautodev/webserver/device/internal/core"
	_ "github.com/uiautodev/uiautodev/webserver/device/internal/platforms"
)

// DeviceType identifies a device platform.
type DeviceType = core.DeviceType

const (
	Android   = core.Android
	IOS       = core.IOS
	HarmonyOS = core.HarmonyOS
	Demo      = core.Demo
	MyT       = core.MyT
)

type DeviceIDInfo = core.DeviceIDInfo

type DeviceKind = core.DeviceKind

const (
	DeviceKindPhysical   = core.DeviceKindPhysical
	DeviceKindEmulator   = core.DeviceKindEmulator
	DeviceKindSimulator  = core.DeviceKindSimulator
	DeviceKindVPhone     = core.DeviceKindVPhone
	DeviceKindCloudphone = core.DeviceKindCloudphone
	DeviceKindDemo       = core.DeviceKindDemo
	DeviceKindMyT        = core.DeviceKindMyT
)

// ParseDeviceID parses a global device ID into its platform and serial.
func ParseDeviceID(deviceId string) (*DeviceIDInfo, error) {
	return core.ParseDeviceID(deviceId)
}

// RemoteDeviceResolver resolves a device ID that is not handled by the local
// platform factories, e.g. a master-wide remote device ID.
type RemoteDeviceResolver func(deviceID string) (Device, bool)

var remoteDeviceResolver RemoteDeviceResolver

// RegisterRemoteDeviceResolver installs the resolver used by NewDevice for
// non-local device IDs. Passing nil clears it.
func RegisterRemoteDeviceResolver(resolver RemoteDeviceResolver) {
	remoteDeviceResolver = resolver
}

// NewDevice creates a device from its global device ID.
func NewDevice(deviceId string) (*DeviceWrapper, error) {
	if remoteDeviceResolver != nil {
		if remoteDevice, ok := remoteDeviceResolver(deviceId); ok {
			return &DeviceWrapper{Device: remoteDevice}, nil
		}
	}
	idInfo, err := ParseDeviceID(deviceId)
	if err != nil {
		return nil, err
	}
	dev, err := core.NewPlatformDevice(idInfo.Type, idInfo.Serial)
	if err != nil {
		return nil, err
	}
	return &DeviceWrapper{Device: dev}, nil
}
