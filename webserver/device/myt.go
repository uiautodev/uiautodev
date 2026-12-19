package device

import "github.com/uiautodev/uiautodev/webserver/device/myt"

type MYTDevice = myt.MYTDevice
type MYTDeviceManager = myt.MYTDeviceManager

var (
	ConfigureMYT              = myt.ConfigureMYT
	NewMYTDevice              = myt.NewMYTDevice
	NormalizeMYTHostIP        = myt.NormalizeMYTHostIP
	RefreshMYT                = myt.RefreshMYT
	ResetMYTForTest           = myt.ResetMYTForTest
	SetMYTLoopDisabledForTest = myt.SetMYTLoopDisabledForTest
)
