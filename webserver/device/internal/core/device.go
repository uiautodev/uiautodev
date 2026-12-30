package core

import (
	"image"
	"net"
)

// Screen represents a display/screen on the device
type Screen struct {
	ID string `json:"id" example:"0"`
}

// DeviceKind identifies the concrete kind of a device, exposed as device_type.
type DeviceKind string

const (
	DeviceKindPhysical   DeviceKind = "physical"
	DeviceKindEmulator   DeviceKind = "emulator"
	DeviceKindSimulator  DeviceKind = "simulator"
	DeviceKindVPhone     DeviceKind = "vphone"
	DeviceKindCloudphone DeviceKind = "cloudphone"
	DeviceKindDemo       DeviceKind = "demo"
	DeviceKindMyT        DeviceKind = "myt"
)

// Valid reports whether the kind is one of the known concrete device kinds.
func (k DeviceKind) Valid() bool {
	switch k {
	case DeviceKindPhysical, DeviceKindEmulator, DeviceKindSimulator, DeviceKindVPhone, DeviceKindCloudphone, DeviceKindDemo, DeviceKindMyT:
		return true
	default:
		return false
	}
}

// DeviceInfo represents the device information returned by the API
type DeviceInfo struct {
	Platform   string                 `json:"platform"`
	DeviceType DeviceKind             `json:"device_type,omitempty"`
	ID         string                 `json:"id"`
	Props      map[string]interface{} `json:"props"`
	Disabled   bool                   `json:"disabled"`
}

type DeviceConnectInfo struct {
	Type      string `json:"type" example:"tcp"`
	Transport string `json:"transport" example:"adb"`
	Endpoint  string `json:"endpoint" example:"localhost:5037"`
}

// ScreenSize is the width/height response shape used by the device API.
type ScreenSize struct {
	Width  int `json:"width" example:"1080"`
	Height int `json:"height" example:"1920"`
}

// ShellRequest is the request body for running a shell command on a device.
type ShellRequest struct {
	Command string `json:"command" example:"getprop ro.product.model"`
	Timeout int64  `json:"timeout,omitempty"` // milliseconds
}

// ShellResult is the response shape for shell execution.
type ShellResult struct {
	Output string `json:"output" example:"Pixel 7"`
}

// TapRequest is the request body for the tap action.
type TapRequest struct {
	X            float64  `json:"x" example:"100"`
	Y            float64  `json:"y" example:"200"`
	ScreenWidth  *float64 `json:"screenWidth,omitempty"`
	ScreenHeight *float64 `json:"screenHeight,omitempty"`
}

// SwipeRequest is the request body for the swipe action.
type SwipeRequest struct {
	X1           float64  `json:"x1" example:"100"`
	Y1           float64  `json:"y1" example:"200"`
	X2           float64  `json:"x2" example:"400"`
	Y2           float64  `json:"y2" example:"600"`
	DurationMs   int      `json:"durationMs" example:"300"`
	ScreenWidth  *float64 `json:"screenWidth,omitempty"`
	ScreenHeight *float64 `json:"screenHeight,omitempty"`
}

// LongPressRequest is the request body for the long-press action.
type LongPressRequest struct {
	X            float64  `json:"x" example:"100"`
	Y            float64  `json:"y" example:"200"`
	DurationMs   int      `json:"durationMs" example:"1000"`
	ScreenWidth  *float64 `json:"screenWidth,omitempty"`
	ScreenHeight *float64 `json:"screenHeight,omitempty"`
}

// PressKeyRequest is the request body for the press-key action.
type PressKeyRequest struct {
	Key       KeyName   `json:"key"`
	MetaState MetaState `json:"metaState,omitempty"`
}

// InputTextRequest is the request body for the input-text action.
type InputTextRequest struct {
	Text string `json:"text" example:"hello world"`
}

// Device is an abstraction over platform-specific device operations.
type Device interface {
	Info() DeviceInfo
	GetScreenSize() (w int, h int, err error)
	Tap(x, y int) error
	LongPress(x, y, durationMs int) error
	Swipe(x1, y1, x2, y2, durationMs int) error
	InputText(text string) error
	ClearText() error
	PressKey(keyName KeyName, metaState MetaState) error
	Screenshot() (image.Image, error)
	GetScreens() ([]Screen, error)
	GetUITree() (*Node, error)
	AcquireDeviceConnect() (*DeviceConnectInfo, error)
	// ReleaseDeviceConnect closes the forwarding port. The bool reports whether
	// a port was actually open, so callers only log a release when there was
	// something to close.
	ReleaseDeviceConnect() (bool, error)
	Connect(socketAddr string) (net.Conn, error)
}

// DeviceManager enumerates device serial numbers for a platform.
type DeviceManager interface {
	ListSerials() ([]string, error)
}

// Platform bundles the constructors and watcher for one device platform.
type Platform interface {
	NewDevice(serial string) (Device, error)
	NewDeviceManager() DeviceManager
	WatchDevices(onChange func())
}
