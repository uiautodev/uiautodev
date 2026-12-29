package device

import "github.com/uiautodev/uiautodev/webserver/device/harmony"

type HarmonyOSDevice = harmony.HarmonyOSDevice
type HarmonyOSDeviceManager = harmony.HarmonyOSDeviceManager

var (
	HDCPath            = harmony.HDCPath
	NewHarmonyOSDevice = harmony.NewHarmonyOSDevice

	NormalizeHarmonyWirelessAddress = harmony.NormalizeWirelessAddress
	ListHarmonyTargets              = harmony.ListTargets
	ConnectHarmonyWireless          = harmony.ConnectWireless
	DisconnectHarmonyWireless       = harmony.DisconnectWireless
)
