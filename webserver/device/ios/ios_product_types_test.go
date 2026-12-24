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
	assert.Equal(t, "iPhone17,1", iosProductTypeForModelName("iPhone 16 Pro"))
	assert.Equal(t, "iPhone12,8", iosProductTypeForModelName("iPhone SE (2nd generation)"))
	assert.Equal(t, "", iosProductTypeForModelName("Unknown Model"))
}

func TestIOSInfoPhysicalProductType(t *testing.T) {
	origTypeLookup := iosProductTypeLookup
	origVersionLookup := iosProductVersionLookup
	iosProductTypeLookup = func(udid string) string {
		if udid != "udid-physical-model" {
			t.Errorf("lookup udid = %q", udid)
		}
		return "iPhone14,2"
	}
	iosProductVersionLookup = func(string) string { return "17.4" }
	resetIOSVersionCacheForTest()
	t.Cleanup(func() {
		iosProductTypeLookup = origTypeLookup
		iosProductVersionLookup = origVersionLookup
		resetIOSVersionCacheForTest()
	})

	info := NewIOSDevice("udid-physical-model").Info()
	assert.Equal(t, "iPhone14,2", info.Props["product_type"])
	assert.Equal(t, "iPhone 13 Pro", info.Props["model"])
}

func TestIOSInfoSimulatorProductType(t *testing.T) {
	origLister := simulatorDeviceLister
	origVersionLookup := iosProductVersionLookup
	iosProductVersionLookup = func(string) string { return "" }
	simulatorDeviceLister = func() ([]simulatorDevice, error) {
		return []simulatorDevice{{
			UDID:    "AAAAAAAA-1111-2222-3333-444444444444",
			Name:    "iPhone 16 Pro",
			Runtime: "com.apple.CoreSimulator.SimRuntime.iOS-18-3",
		}}, nil
	}
	resetIOSVersionCacheForTest()
	resetSimulatorDeviceListCacheForTest()
	t.Cleanup(func() {
		simulatorDeviceLister = origLister
		iosProductVersionLookup = origVersionLookup
		resetIOSVersionCacheForTest()
		resetSimulatorDeviceListCacheForTest()
	})

	info := (&IOSDevice{udid: "AAAAAAAA-1111-2222-3333-444444444444", simulator: true}).Info()
	assert.Equal(t, "iPhone17,1", info.Props["product_type"])
	assert.Equal(t, "iPhone 16 Pro", info.Props["model"])
}

func TestVPhoneInfoPropsProductTypeAndModel(t *testing.T) {
	clearVPhoneCaches(t)
	vphoneStubCLIWithList(t, `[{"name":"TestMachine","udid":"0000FE01-9F706D2A0802C953","restoreInfo":{"device":"iPhone12,8","ios":{"version":"17.4","build":"21E219"}}}]`)

	props := vphoneInfoProps("0000FE01-9F706D2A0802C953")
	assert.Equal(t, "iPhone12,8", props["product_type"])
	assert.Equal(t, "iPhone SE 2nd", props["model"])
	assert.NotContains(t, props, "product")
}
