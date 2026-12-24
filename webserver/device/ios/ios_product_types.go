package ios

// iosProductTypeModels maps Apple hardware product identifiers (the
// ProductType reported by lockdown and the restore manifest) to marketing
// model names. Keep identifiers as the source of truth: simulator devices use
// the reverse lookup when they only expose a marketing name.
var iosProductTypeModels = map[string]string{
	"iPad1,1":    "iPad 1",
	"iPad11,1":   "iPad mini 5 (WiFi)",
	"iPad11,2":   "iPad mini 5 (Cellular)",
	"iPad11,3":   "iPad Air 3 (WiFi)",
	"iPad11,4":   "iPad Air 3 (Cellular)",
	"iPad11,6":   "iPad 8 (WiFi)",
	"iPad11,7":   "iPad 8 (Cellular)",
	"iPad12,1":   "iPad (WiFi, 9th generation)",
	"iPad12,2":   "iPad (Cellular, 9th generation)",
	"iPad13,1":   "iPad Air 4 (WiFi)",
	"iPad13,10":  "iPad Pro (12.9-inch, Cellular) (5th generation)",
	"iPad13,11":  "iPad Pro (12.9-inch, Cellular) (5th generation)",
	"iPad13,16":  "iPad Air 5 (WiFi)",
	"iPad13,17":  "iPad Air 5 (Cellular)",
	"iPad13,18":  "iPad (WiFi, 10th generation)",
	"iPad13,19":  "iPad (Cellular, 10th generation)",
	"iPad13,2":   "iPad Air 4 (Cellular)",
	"iPad13,4":   "iPad Pro (11-inch, WiFi) (3rd generation)",
	"iPad13,5":   "iPad Pro (11-inch, Cellular) (3rd generation)",
	"iPad13,6":   "iPad Pro (11-inch, WiFi) (3rd generation)",
	"iPad13,7":   "iPad Pro (11-inch, Cellular) (3rd generation)",
	"iPad13,8":   "iPad Pro (12.9-inch, WiFi) (5th generation)",
	"iPad13,9":   "iPad Pro (12.9-inch, WiFi) (5th generation)",
	"iPad14,1":   "iPad mini 6 (WiFi)",
	"iPad14,10":  "iPad Air (M2, 13-inch, WiFi)",
	"iPad14,11":  "iPad Air (M2, 13-inch, Cellular)",
	"iPad14,2":   "iPad mini 6 (Cellular)",
	"iPad14,3":   "iPad Pro (11-inch, WiFi) (4th generation)",
	"iPad14,4":   "iPad Pro (11-inch, Cellular) (4th generation)",
	"iPad14,5":   "iPad Pro (12.9-inch, WiFi) (6th generation)",
	"iPad14,6":   "iPad Pro (12.9-inch, Cellular) (6th generation)",
	"iPad14,8":   "iPad Air (M2, 11-inch, WiFi)",
	"iPad14,9":   "iPad Air (M2, 11-inch, Cellular)",
	"iPad15,3":   "iPad Air 11-inch (M3, WiFi)",
	"iPad15,4":   "iPad Air 11-inch (M3, Cellular)",
	"iPad15,5":   "iPad Air 13-inch (M3, WiFi)",
	"iPad15,6":   "iPad Air 13-inch (M3, Cellular)",
	"iPad15,7":   "iPad (A16, WiFi)",
	"iPad15,8":   "iPad (A16, Cellular)",
	"iPad16,1":   "iPad mini (A17 Pro, WiFi)",
	"iPad16,10":  "iPad Air 13-inch (M4, WiFi)",
	"iPad16,11":  "iPad Air 13-inch (M4, Cellular)",
	"iPad16,2":   "iPad mini (A17 Pro, Cellular)",
	"iPad16,3":   "iPad Pro (M4, 11-inch, WiFi)",
	"iPad16,4":   "iPad Pro (M4, 11-inch, Cellular)",
	"iPad16,5":   "iPad Pro (M4, 13-inch, WiFi)",
	"iPad16,6":   "iPad Pro (M4, 13-inch, Cellular)",
	"iPad16,8":   "iPad Air 11-inch (M4, WiFi)",
	"iPad16,9":   "iPad Air 11-inch (M4, Cellular)",
	"iPad17,1":   "iPad Pro 11-inch (M5, WiFi)",
	"iPad17,2":   "iPad Pro 11-inch (M5, Cellular)",
	"iPad17,3":   "iPad Pro 13-inch (M5, WiFi)",
	"iPad17,4":   "iPad Pro 13-inch (M5, Cellular)",
	"iPad19,1":   "iPad mini (A20 Pro, WiFi)",
	"iPad19,2":   "iPad mini (A20 Pro, Cellular)",
	"iPad2,1":    "iPad 2 (WiFi)",
	"iPad2,2":    "iPad 2 (GSM)",
	"iPad2,3":    "iPad 2 (CDMA)",
	"iPad2,4":    "iPad 2 (Mid 2012)",
	"iPad2,5":    "iPad mini (WiFi)",
	"iPad2,6":    "iPad mini (GSM)",
	"iPad2,7":    "iPad mini (Global)",
	"iPad3,1":    "iPad 3 (WiFi)",
	"iPad3,2":    "iPad 3 (CDMA)",
	"iPad3,3":    "iPad 3 (GSM)",
	"iPad3,4":    "iPad 4 (WiFi)",
	"iPad3,5":    "iPad 4 (GSM)",
	"iPad3,6":    "iPad 4 (Global)",
	"iPad4,1":    "iPad Air (WiFi)",
	"iPad4,2":    "iPad Air (Cellular)",
	"iPad4,3":    "iPad Air (China)",
	"iPad4,4":    "iPad mini 2 (WiFi)",
	"iPad4,5":    "iPad mini 2 (Cellular)",
	"iPad4,6":    "iPad mini 2 (China)",
	"iPad4,7":    "iPad mini 3 (WiFi)",
	"iPad4,8":    "iPad mini 3 (Cellular)",
	"iPad4,9":    "iPad mini 3 (China)",
	"iPad5,1":    "iPad mini 4 (WiFi)",
	"iPad5,2":    "iPad mini 4 (Cellular)",
	"iPad5,3":    "iPad Air 2 (WiFi)",
	"iPad5,4":    "iPad Air 2 (Cellular)",
	"iPad6,11":   "iPad 5 (WiFi)",
	"iPad6,12":   "iPad 5 (Cellular)",
	"iPad6,3":    "iPad Pro 9.7-inch (WiFi)",
	"iPad6,4":    "iPad Pro 9.7-inch (Cellular)",
	"iPad6,7":    "iPad Pro 12.9-inch (WiFi)",
	"iPad6,8":    "iPad Pro 12.9-inch (Cellular)",
	"iPad7,1":    "iPad Pro 2 (12.9-inch, WiFi)",
	"iPad7,11":   "iPad 7 (WiFi)",
	"iPad7,12":   "iPad 7 (Cellular)",
	"iPad7,2":    "iPad Pro 2 (12.9-inch, Cellular)",
	"iPad7,3":    "iPad Pro (10.5-inch, WiFi)",
	"iPad7,4":    "iPad Pro (10.5-inch, Cellular)",
	"iPad7,5":    "iPad 6 (WiFi)",
	"iPad7,6":    "iPad 6 (Cellular)",
	"iPad8,1":    "iPad Pro 3 (11-inch, WiFi)",
	"iPad8,10":   "iPad Pro 4 (11-inch, Cellular)",
	"iPad8,11":   "iPad Pro 4 (12.9-inch, WiFi)",
	"iPad8,12":   "iPad Pro 4 (12.9-inch, Cellular)",
	"iPad8,2":    "iPad Pro 3 (11-inch, WiFi, 1TB Model)",
	"iPad8,3":    "iPad Pro 3 (11-inch, Cellular)",
	"iPad8,4":    "iPad Pro 3 (11-inch, Cellular, 1TB Model)",
	"iPad8,5":    "iPad Pro 3 (12.9-inch, WiFi)",
	"iPad8,6":    "iPad Pro 3 (12.9-inch, WiFi, 1TB Model)",
	"iPad8,7":    "iPad Pro 3 (12.9-inch, Cellular)",
	"iPad8,8":    "iPad Pro 3 (12.9-inch, Cellular, 1TB Model)",
	"iPad8,9":    "iPad Pro 4 (11-inch, WiFi)",
	"iPhone1,1":  "iPhone 2G",
	"iPhone1,2":  "iPhone 3G",
	"iPhone10,1": "iPhone 8 (Global)",
	"iPhone10,2": "iPhone 8 Plus (Global)",
	"iPhone10,3": "iPhone X (Global)",
	"iPhone10,4": "iPhone 8 (GSM)",
	"iPhone10,5": "iPhone 8 Plus (GSM)",
	"iPhone10,6": "iPhone X (GSM)",
	"iPhone11,2": "iPhone XS",
	"iPhone11,4": "iPhone XS Max (China)",
	"iPhone11,6": "iPhone XS Max",
	"iPhone11,8": "iPhone XR",
	"iPhone12,1": "iPhone 11",
	"iPhone12,3": "iPhone 11 Pro",
	"iPhone12,5": "iPhone 11 Pro Max",
	"iPhone12,8": "iPhone SE 2nd",
	"iPhone13,1": "iPhone 12 mini",
	"iPhone13,2": "iPhone 12",
	"iPhone13,3": "iPhone 12 Pro",
	"iPhone13,4": "iPhone 12 Pro Max",
	"iPhone14,2": "iPhone 13 Pro",
	"iPhone14,3": "iPhone 13 Pro Max",
	"iPhone14,4": "iPhone 13 mini",
	"iPhone14,5": "iPhone 13",
	"iPhone14,6": "iPhone SE (3rd generation)",
	"iPhone14,7": "iPhone 14",
	"iPhone14,8": "iPhone 14 Plus",
	"iPhone15,2": "iPhone 14 Pro",
	"iPhone15,3": "iPhone 14 Pro Max",
	"iPhone15,4": "iPhone 15",
	"iPhone15,5": "iPhone 15 Plus",
	"iPhone16,1": "iPhone 15 Pro",
	"iPhone16,2": "iPhone 15 Pro Max",
	"iPhone17,1": "iPhone 16 Pro",
	"iPhone17,2": "iPhone 16 Pro Max",
	"iPhone17,3": "iPhone 16",
	"iPhone17,4": "iPhone 16 Plus",
	"iPhone17,5": "iPhone 16e",
	"iPhone18,1": "iPhone 17 Pro",
	"iPhone18,2": "iPhone 17 Pro Max",
	"iPhone18,3": "iPhone 17",
	"iPhone18,4": "iPhone Air",
	"iPhone18,5": "iPhone 17e",
	"iPhone19,2": "iPhone 18 Pro",
	"iPhone19,3": "iPhone 18 Pro Max (US)",
	"iPhone19,4": "iPhone Duo",
	"iPhone19,7": "iPhone 18 Pro Max",
	"iPhone2,1":  "iPhone 3GS",
	"iPhone3,1":  "iPhone 4 (GSM)",
	"iPhone3,2":  "iPhone 4 (GSM / 2012)",
	"iPhone3,3":  "iPhone 4 (CDMA)",
	"iPhone4,1":  "iPhone 4s",
	"iPhone5,1":  "iPhone 5 (GSM)",
	"iPhone5,2":  "iPhone 5 (Global)",
	"iPhone5,3":  "iPhone 5c (GSM)",
	"iPhone5,4":  "iPhone 5c (Global)",
	"iPhone6,1":  "iPhone 5s (GSM)",
	"iPhone6,2":  "iPhone 5s (Global)",
	"iPhone7,1":  "iPhone 6+",
	"iPhone7,2":  "iPhone 6",
	"iPhone8,1":  "iPhone 6s",
	"iPhone8,2":  "iPhone 6s+",
	"iPhone8,4":  "iPhone SE",
	"iPhone9,1":  "iPhone 7 (Global)",
	"iPhone9,2":  "iPhone 7 Plus (Global)",
	"iPhone9,3":  "iPhone 7 (GSM)",
	"iPhone9,4":  "iPhone 7 Plus (GSM)",
	// iPhone99,11 is Apple's PCC research virtual iPhone product type used by vphone.
	"iPhone99,11": "Virtual iPhone",
	"iPod1,1":     "iPod touch 1G",
	"iPod2,1":     "iPod touch 2G",
	"iPod3,1":     "iPod touch 3",
	"iPod4,1":     "iPod touch 4",
	"iPod5,1":     "iPod touch 5",
	"iPod7,1":     "iPod touch 6",
	"iPod9,1":     "iPod touch 7",
}

var iosModelProductTypes = func() map[string]string {
	counts := make(map[string]int, len(iosProductTypeModels))
	for _, model := range iosProductTypeModels {
		counts[model]++
	}
	out := make(map[string]string, len(iosProductTypeModels))
	for productType, model := range iosProductTypeModels {
		if counts[model] == 1 {
			out[model] = productType
		}
	}
	return out
}()

// iosModelAliases maps simulator marketing names to product types whose
// display name uses a localized or shorter label.
var iosModelAliases = map[string]string{
	"iPhone SE (2020)":           "iPhone12,8",
	"iPhone SE (2nd generation)": "iPhone12,8",
	"iPhone SE 第二代":              "iPhone12,8",
}

// iosModelName resolves a product identifier such as "iPhone14,2" to its
// marketing model name ("iPhone 13 Pro"). Unknown identifiers fall back to the
// identifier itself so the model field is never empty when a product type is
// known.
func iosModelName(productType string) string {
	if model, ok := iosProductTypeModels[productType]; ok {
		return model
	}
	return productType
}

// iosProductTypeForModelName resolves a marketing model name such as
// "iPhone 16 Pro" to its product identifier. It returns "" for unknown or
// ambiguous names.
func iosProductTypeForModelName(model string) string {
	if productType, ok := iosModelProductTypes[model]; ok {
		return productType
	}
	return iosModelAliases[model]
}
