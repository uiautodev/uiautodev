// Package platforms is the composition root that registers every device
// platform with the core registry.
package platforms

import (
	"github.com/uiautodev/uiautodev/webserver/device/android"
	"github.com/uiautodev/uiautodev/webserver/device/demo"
	"github.com/uiautodev/uiautodev/webserver/device/harmony"
	"github.com/uiautodev/uiautodev/webserver/device/internal/core"
	"github.com/uiautodev/uiautodev/webserver/device/ios"
	"github.com/uiautodev/uiautodev/webserver/device/myt"
)

func init() {
	register(core.Android,
		func(serial string) (core.Device, error) { return android.NewAndroidDevice(serial), nil },
		func() core.DeviceManager { return &android.AndroidDeviceManager{} },
		android.WatchDevices,
	)
	register(core.IOS,
		func(serial string) (core.Device, error) {
			if ios.IsVPhoneDevice(serial) {
				return ios.NewVPhoneDevice(serial), nil
			}
			return ios.NewIOSDevice(serial), nil
		},
		func() core.DeviceManager { return &ios.IOSDeviceManager{} },
		ios.WatchDevices,
	)
	register(core.HarmonyOS,
		func(serial string) (core.Device, error) { return harmony.NewHarmonyOSDevice(serial), nil },
		func() core.DeviceManager { return &harmony.HarmonyOSDeviceManager{} },
		harmony.WatchDevices,
	)
	register(core.Demo,
		func(serial string) (core.Device, error) { return demo.NewDemoDevice(serial), nil },
		func() core.DeviceManager { return &demo.DemoDeviceManager{} },
		func(func()) {},
	)
	register(core.MyT,
		func(serial string) (core.Device, error) { return myt.NewMYTDevice(serial) },
		func() core.DeviceManager { return &myt.MYTDeviceManager{} },
		myt.WatchDevices,
	)
}

func register(deviceType core.DeviceType, newDevice func(string) (core.Device, error), newManager func() core.DeviceManager, watch func(func())) {
	core.RegisterPlatform(deviceType, platform{
		newDevice:  newDevice,
		newManager: newManager,
		watch:      watch,
	})
}

type platform struct {
	newDevice  func(string) (core.Device, error)
	newManager func() core.DeviceManager
	watch      func(func())
}

func (p platform) NewDevice(serial string) (core.Device, error) { return p.newDevice(serial) }
func (p platform) NewDeviceManager() core.DeviceManager         { return p.newManager() }
func (p platform) WatchDevices(onChange func())                 { p.watch(onChange) }
