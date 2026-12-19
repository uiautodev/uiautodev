package device

import (
	"github.com/uiautodev/uiautodev/webserver/device/android"
	"github.com/uiautodev/uiautodev/webserver/device/internal/core"
)

type AndroidDevice = android.AndroidDevice
type AndroidDeviceManager = android.AndroidDeviceManager
type ScrcpyService = android.ScrcpyService
type WebsocketRWWrapper = android.WebsocketRWWrapper
type EncoderInfo = core.EncoderInfo
type EncoderList = core.EncoderList

var (
	AdbPath                = android.AdbPath
	NewAndroidDevice       = android.NewAndroidDevice
	NewScrcpyService       = android.NewScrcpyService
	SetAllowRemoteAndroid  = android.SetAllowRemoteAndroid
	AllowRemoteAndroid     = android.AllowRemoteAndroid
	IsNetworkAndroidSerial = android.IsNetworkAndroidSerial
	ListAndroidEncoders    = android.ListAndroidEncoders
)
