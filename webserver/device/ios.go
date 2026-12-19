package device

import "github.com/uiautodev/uiautodev/webserver/device/ios"

type IOSConfig = ios.IOSConfig
type IOSDevice = ios.IOSDevice
type IOSDeviceManager = ios.IOSDeviceManager

type VPhoneBuild = ios.VPhoneBuild
type VPhoneClient = ios.VPhoneClient
type VPhoneFirmware = ios.VPhoneFirmware
type VPhoneMachine = ios.VPhoneMachine
type VPhoneNetwork = ios.VPhoneNetwork
type VPhoneRunState = ios.VPhoneRunState
type VPhoneTouchPhase = ios.VPhoneTouchPhase

type WDAAction = ios.WDAAction
type WDAActionsRequest = ios.WDAActionsRequest
type WDAAppInfo = ios.WDAAppInfo
type WDAClient = ios.WDAClient
type WDAElement = ios.WDAElement
type WDAKeyAction = ios.WDAKeyAction
type WDAKeyActionsRequest = ios.WDAKeyActionsRequest
type WDAKeySource = ios.WDAKeySource
type WDAKeysRequest = ios.WDAKeysRequest
type WDAParams = ios.WDAParams
type WDAPointerAction = ios.WDAPointerAction
type WDARect = ios.WDARect
type WDAResponse = ios.WDAResponse
type WDASessionResponse = ios.WDASessionResponse
type WDAStatusResponse = ios.WDAStatusResponse

const (
	DefaultWDABundleID  = ios.DefaultWDABundleID
	DefaultWDAMJPEGPort = ios.DefaultWDAMJPEGPort
	DefaultWDAPort      = ios.DefaultWDAPort

	VPhoneRunning   = ios.VPhoneRunning
	VPhoneStopped   = ios.VPhoneStopped
	VPhoneTouchDown = ios.VPhoneTouchDown
	VPhoneTouchMove = ios.VPhoneTouchMove
	VPhoneTouchUp   = ios.VPhoneTouchUp
)

var (
	ErrVPhoneNotRunning = ios.ErrVPhoneNotRunning

	CheckIOSUserspaceTunnel           = ios.CheckIOSUserspaceTunnel
	CheckIOSUserspaceTunnelForDevice  = ios.CheckIOSUserspaceTunnelForDevice
	CheckVPhoneRunning                = ios.CheckVPhoneRunning
	EnsureIOSUserspaceTunnel          = ios.EnsureIOSUserspaceTunnel
	EnsureIOSUserspaceTunnelForDevice = ios.EnsureIOSUserspaceTunnelForDevice
	IOSPath                           = ios.IOSPath
	IsVPhoneDevice                    = ios.IsVPhoneDevice
	NewIOSDevice                      = ios.NewIOSDevice
	NewVPhoneClient                   = ios.NewVPhoneClient
	NewWDAClient                      = ios.NewWDAClient
	NewWDAClientWithTransport         = ios.NewWDAClientWithTransport
	SetIOSConfigResolver              = ios.SetIOSConfigResolver
	SetVPhoneConfigDir                = ios.SetVPhoneConfigDir
	StartIOSWDAWatcher                = ios.StartIOSWDAWatcher
	VPhoneCLIPath                     = ios.VPhoneCLIPath
	VPhoneLibraryRoot                 = ios.VPhoneLibraryRoot
)
