package device

import "github.com/uiautodev/uiautodev/webserver/device/internal/core"

type DeviceInfo = core.DeviceInfo
type Screen = core.Screen
type DeviceConnectInfo = core.DeviceConnectInfo
type ScreenSize = core.ScreenSize
type ShellRequest = core.ShellRequest
type ShellResult = core.ShellResult
type TapRequest = core.TapRequest
type LongPressRequest = core.LongPressRequest
type SwipeRequest = core.SwipeRequest
type PressKeyRequest = core.PressKeyRequest
type InputTextRequest = core.InputTextRequest

type ClipboardKind = core.ClipboardKind
type ClipboardImage = core.ClipboardImage
type ClipboardContent = core.ClipboardContent

const (
	ClipboardKindText      = core.ClipboardKindText
	ClipboardKindImage     = core.ClipboardKindImage
	MaxClipboardImageBytes = core.MaxClipboardImageBytes
)

type UITreeBackend = core.UITreeBackend

const (
	UITreeBackendA11y        = core.UITreeBackendA11y
	UITreeBackendYadb        = core.UITreeBackendYadb
	UITreeBackendUiautomator = core.UITreeBackendUiautomator
)

var (
	NormalizeClipboardContent    = core.NormalizeClipboardContent
	ErrClipboardImageUnsupported = core.ErrClipboardImageUnsupported
)

// ClipboardDevice is implemented by devices that expose the system clipboard.
// An empty clipboard is reported as empty text, not an error. Image support is
// optional: devices without it return ErrClipboardImageUnsupported.
type ClipboardDevice interface {
	ReadClipboard() (ClipboardContent, error)
	WriteClipboard(content ClipboardContent) error
}

// UITreeBackendDumper is implemented by devices that support choosing the UI
// hierarchy dump backend. Devices without it always use their default method.
type UITreeBackendDumper interface {
	GetUITreeWithBackend(backend UITreeBackend) (*Node, error)
}

// Device is an abstraction over platform-specific device operations.
type Device = core.Device

// RemoteDevice marks a device proxied from another node. Its
// ReleaseDeviceConnect releases the whole device on the slave, so per-identity
// cleanup must not call it.
type RemoteDevice interface {
	IsRemoteDevice() bool
}

type DeviceManager = core.DeviceManager

// DeviceWrapper adds API-oriented helpers around a Device implementation.
type DeviceWrapper struct {
	Device
}

func (ed *DeviceWrapper) Serial() string {
	info := ed.Info()
	return info.ID
}

// GetUITreeWithBackend dumps the UI hierarchy using the requested backend when
// the underlying device supports it, otherwise it falls back to the default.
func (ed *DeviceWrapper) GetUITreeWithBackend(backend UITreeBackend) (*Node, error) {
	if d, ok := ed.Device.(UITreeBackendDumper); ok {
		return d.GetUITreeWithBackend(backend)
	}
	return ed.GetUITree()
}

func (ed *DeviceWrapper) DumpXML() (string, error) {
	node, err := ed.GetUITree()
	if err != nil {
		return "", err
	}
	return node.ToXML()
}

func (ed *DeviceWrapper) FindElementsByXpath(xpath string) ([]string, error) {
	node, err := ed.GetUITree()
	if err != nil {
		return nil, err
	}
	xmlContent, err := node.ToXML()
	if err != nil {
		return nil, err
	}
	return FindElementsByXpath(xmlContent, xpath)
}

// NewDeviceManager returns the device manager for a platform.
func NewDeviceManager(deviceType DeviceType) DeviceManager {
	return core.NewPlatformDeviceManager(deviceType)
}

var _ Device = (*DeviceWrapper)(nil)
