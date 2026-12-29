package ios

import (
	"testing"

	"github.com/stretchr/testify/assert"
)

func TestIOSModelNameMapping(t *testing.T) {
	assert.Equal(t, "iPhone 13 Pro", iosModelName("iPhone14,2"))
	assert.Equal(t, "iPhone 16", iosModelName("iPhone17,3"))
	assert.Equal(t, "Virtual iPhone", iosModelName("iPhone99,11"))
	assert.Equal(t, "iPhone SE 2nd", iosModelName("iPhone12,8"))
	assert.Equal(t, "Unknown99,1", iosModelName("Unknown99,1"))
}

func TestIOSInfoPhysicalProductType(t *testing.T) {
	origLookup := iosPhysicalInfoLookup
	calls := 0
	iosPhysicalInfoLookup = func(udid string) iosPhysicalInfo {
		if udid != "udid-physical-model" {
			t.Errorf("lookup udid = %q", udid)
		}
		calls++
		return iosPhysicalInfo{productType: "iPhone14,2", version: "17.4"}
	}
	resetIOSVersionCacheForTest()
	t.Cleanup(func() {
		iosPhysicalInfoLookup = origLookup
		resetIOSVersionCacheForTest()
	})

	for i := 0; i < 2; i++ {
		info := NewIOSDevice("udid-physical-model").Info()
		assert.Equal(t, "iPhone14,2", info.Props["product_type"])
		assert.Equal(t, "iPhone 13 Pro", info.Props["model"])
		assert.Equal(t, "17.4", info.Props["os_version"])
	}
	assert.Equal(t, 1, calls, "cold Info() must use one cached lockdown query")
}

func TestIOSInfoSimulatorProductType(t *testing.T) {
	origLister := simulatorDeviceLister
	origTypeLister := simulatorDeviceTypeLister
	origPhysicalLookup := iosPhysicalInfoLookup
	iosPhysicalInfoLookup = func(string) iosPhysicalInfo { return iosPhysicalInfo{} }
	simulatorDeviceLister = func() ([]simulatorDevice, error) {
		return []simulatorDevice{{
			UDID:                 "AAAAAAAA-1111-2222-3333-444444444444",
			Name:                 "My iPhone",
			Runtime:              "com.apple.CoreSimulator.SimRuntime.iOS-18-3",
			DeviceTypeIdentifier: "com.apple.CoreSimulator.SimDeviceType.iPhone-16-Pro",
		}}, nil
	}
	simulatorDeviceTypeLister = func() (map[string]string, error) {
		return map[string]string{
			"com.apple.CoreSimulator.SimDeviceType.iPhone-16-Pro": "iPhone17,1",
		}, nil
	}
	resetIOSVersionCacheForTest()
	resetSimulatorDeviceListCacheForTest()
	t.Cleanup(func() {
		simulatorDeviceLister = origLister
		simulatorDeviceTypeLister = origTypeLister
		iosPhysicalInfoLookup = origPhysicalLookup
		resetIOSVersionCacheForTest()
		resetSimulatorDeviceListCacheForTest()
	})

	info := (&IOSDevice{udid: "AAAAAAAA-1111-2222-3333-444444444444", simulator: true}).Info()
	assert.Equal(t, "iPhone17,1", info.Props["product_type"])
	assert.Equal(t, "iPhone 16 Pro", info.Props["model"])
}

func TestIOSInfoSimulatorProductTypeIgnoresDeviceNameWhenUnknown(t *testing.T) {
	origLister := simulatorDeviceLister
	origTypeLister := simulatorDeviceTypeLister
	origPhysicalLookup := iosPhysicalInfoLookup
	iosPhysicalInfoLookup = func(string) iosPhysicalInfo { return iosPhysicalInfo{} }
	simulatorDeviceLister = func() ([]simulatorDevice, error) {
		return []simulatorDevice{{
			UDID:                 "AAAAAAAA-1111-2222-3333-444444444444",
			Name:                 "iPhone 16 Pro",
			Runtime:              "com.apple.CoreSimulator.SimRuntime.iOS-18-3",
			DeviceTypeIdentifier: "com.apple.CoreSimulator.SimDeviceType.Unknown",
		}}, nil
	}
	simulatorDeviceTypeLister = func() (map[string]string, error) {
		return map[string]string{}, nil
	}
	resetIOSVersionCacheForTest()
	resetSimulatorDeviceListCacheForTest()
	t.Cleanup(func() {
		simulatorDeviceLister = origLister
		simulatorDeviceTypeLister = origTypeLister
		iosPhysicalInfoLookup = origPhysicalLookup
		resetIOSVersionCacheForTest()
		resetSimulatorDeviceListCacheForTest()
	})

	info := (&IOSDevice{udid: "AAAAAAAA-1111-2222-3333-444444444444", simulator: true}).Info()
	assert.NotContains(t, info.Props, "product_type")
	assert.NotContains(t, info.Props, "model")
}

func TestVPhoneInfoPropsProductTypeAndModel(t *testing.T) {
	clearVPhoneCaches(t)
	vphoneStubCLIWithList(t, `[{"name":"TestMachine","udid":"0000FE01-9F706D2A0802C953","restoreInfo":{"device":"iPhone12,8","ios":{"version":"17.4","build":"21E219"}}}]`)

	props := vphoneInfoProps("0000FE01-9F706D2A0802C953")
	assert.Equal(t, "iPhone12,8", props["product_type"])
	assert.Equal(t, "iPhone SE 2nd", props["model"])
	assert.NotContains(t, props, "product")
}
