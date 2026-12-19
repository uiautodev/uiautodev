package iosnative

// NativeControlMinMajorVersion is the iOS major version that switches a
// physical device to native control.
const NativeControlMinMajorVersion = 27

// Node is one accessibility-tree element decoded from remoteAXService.
type Node struct {
	ID       string
	TagName  string
	Rect     Rect
	Props    map[string]string
	Children []Node
}

// Rect is a screen rectangle in points.
type Rect struct {
	X      int
	Y      int
	Width  int
	Height int
}

// KeyName is a logical key that can be pressed on a device.
type KeyName string

// MetaState is the modifier state of a key press.
type MetaState int

// CurrentApp describes the foreground application.
type CurrentApp struct {
	AppID    string `json:"app_id" example:"com.android.chrome"`
	Activity string `json:"activity,omitempty" example:".Settings"`
}

// DeviceLocation is a simulated location.
type DeviceLocation struct {
	Latitude  float64
	Longitude float64
	Altitude  *float64
}

// ScreenStreamCodec selects the frame encoding requested by a stream client.
type ScreenStreamCodec string

// Codec values shared with the stream plumbing.
const (
	ScreenStreamCodecHEVC ScreenStreamCodec = "hevc"
	ScreenStreamCodecJPEG ScreenStreamCodec = "jpeg"
)

// Hardware keys, mirroring the logical key names shared across platforms.
const (
	KeyHome       KeyName = "home"
	KeyBack       KeyName = "back"
	KeyMenu       KeyName = "menu"
	KeyRecents    KeyName = "recents"
	KeyPower      KeyName = "power"
	KeyVolumeUp   KeyName = "volume_up"
	KeyVolumeDown KeyName = "volume_down"

	KeyTab       KeyName = "tab"
	KeySpace     KeyName = "space"
	KeyEnter     KeyName = "enter"
	KeyEscape    KeyName = "escape"
	KeyBackspace KeyName = "backspace"
	KeyDelete    KeyName = "delete"
	KeyCapsLock  KeyName = "caps_lock"
	KeyPageUp    KeyName = "page_up"
	KeyPageDown  KeyName = "page_down"
	KeyInsert    KeyName = "insert"

	KeyDpadUp     KeyName = "dpad_up"
	KeyDpadDown   KeyName = "dpad_down"
	KeyDpadLeft   KeyName = "dpad_left"
	KeyDpadRight  KeyName = "dpad_right"
	KeyDpadCenter KeyName = "dpad_center"

	KeyComma        KeyName = "comma"
	KeyPeriod       KeyName = "period"
	KeyMinus        KeyName = "minus"
	KeyEquals       KeyName = "equals"
	KeySemicolon    KeyName = "semicolon"
	KeyQuote        KeyName = "quote"
	KeySlash        KeyName = "slash"
	KeyBackslash    KeyName = "backslash"
	KeyLeftBracket  KeyName = "left_bracket"
	KeyRightBracket KeyName = "right_bracket"
	KeyBackquote    KeyName = "backquote"
	KeyPlus         KeyName = "plus"
	KeyAt           KeyName = "at"

	MetaNone       MetaState = 0
	MetaShift      MetaState = 0x01
	MetaAlt        MetaState = 0x02
	MetaAltLeft    MetaState = 0x10
	MetaAltRight   MetaState = 0x20
	MetaShiftLeft  MetaState = 0x40
	MetaShiftRight MetaState = 0x80
	MetaCtrl       MetaState = 0x1000
	MetaCtrlLeft   MetaState = 0x2000
	MetaCtrlRight  MetaState = 0x4000
	MetaMeta       MetaState = 0x10000
	MetaMetaLeft   MetaState = 0x20000
	MetaMetaRight  MetaState = 0x40000
)
