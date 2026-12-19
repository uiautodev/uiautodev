package core

import "fmt"

// DeviceType represents the type of device
type DeviceType int

const (
	Android DeviceType = iota
	IOS
	HarmonyOS
	Demo
	MyT
)

// String returns the string representation of DeviceType
func (dt DeviceType) String() string {
	switch dt {
	case Android:
		return "android"
	case IOS:
		return "ios"
	case HarmonyOS:
		return "harmony"
	case Demo:
		return "demo"
	case MyT:
		return "myt"
	default:
		return "unknown"
	}
}

type DeviceIDInfo struct {
	Type   DeviceType
	Name   string
	Serial string
}

func ParseDeviceID(deviceId string) (*DeviceIDInfo, error) {
	if len(deviceId) < 2 {
		return nil, fmt.Errorf("invalid device id")
	}
	prefix := deviceId[:2]
	var deviceType DeviceType
	switch prefix {
	case "a-":
		deviceType = Android
	case "i-":
		deviceType = IOS
	case "h-":
		deviceType = HarmonyOS
	case "d-":
		deviceType = Demo
	case "m-":
		deviceType = MyT
	default:
		return nil, fmt.Errorf("unknown device platform: %s", prefix)
	}

	serial := deviceId[2:]
	return &DeviceIDInfo{
		Type:   deviceType,
		Name:   "",
		Serial: serial,
	}, nil
}
