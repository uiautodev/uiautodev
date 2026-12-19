package device

import "github.com/uiautodev/uiautodev/webserver/device/internal/core"

// KeyName is a logical key that can be pressed on a device.
type KeyName = core.KeyName

const (
	KeyHome       = core.KeyHome
	KeyBack       = core.KeyBack
	KeyMenu       = core.KeyMenu
	KeyRecents    = core.KeyRecents
	KeyPower      = core.KeyPower
	KeyVolumeUp   = core.KeyVolumeUp
	KeyVolumeDown = core.KeyVolumeDown

	KeyTab       = core.KeyTab
	KeySpace     = core.KeySpace
	KeyEnter     = core.KeyEnter
	KeyEscape    = core.KeyEscape
	KeyBackspace = core.KeyBackspace
	KeyDelete    = core.KeyDelete
	KeyCapsLock  = core.KeyCapsLock
	KeyPageUp    = core.KeyPageUp
	KeyPageDown  = core.KeyPageDown
	KeyInsert    = core.KeyInsert

	KeyDpadUp     = core.KeyDpadUp
	KeyDpadDown   = core.KeyDpadDown
	KeyDpadLeft   = core.KeyDpadLeft
	KeyDpadRight  = core.KeyDpadRight
	KeyDpadCenter = core.KeyDpadCenter

	KeyComma        = core.KeyComma
	KeyPeriod       = core.KeyPeriod
	KeyMinus        = core.KeyMinus
	KeyEquals       = core.KeyEquals
	KeySemicolon    = core.KeySemicolon
	KeyQuote        = core.KeyQuote
	KeySlash        = core.KeySlash
	KeyBackslash    = core.KeyBackslash
	KeyLeftBracket  = core.KeyLeftBracket
	KeyRightBracket = core.KeyRightBracket
	KeyBackquote    = core.KeyBackquote
	KeyPlus         = core.KeyPlus
	KeyAt           = core.KeyAt
)

// MetaState is a bitmask of modifier keys held during a key event.
// It mirrors Android's AndroidKeyEventMeta.
type MetaState = core.MetaState

const (
	MetaNone       = core.MetaNone
	MetaShift      = core.MetaShift
	MetaAlt        = core.MetaAlt
	MetaAltLeft    = core.MetaAltLeft
	MetaAltRight   = core.MetaAltRight
	MetaShiftLeft  = core.MetaShiftLeft
	MetaShiftRight = core.MetaShiftRight
	MetaCtrl       = core.MetaCtrl
	MetaCtrlLeft   = core.MetaCtrlLeft
	MetaCtrlRight  = core.MetaCtrlRight
	MetaMeta       = core.MetaMeta
	MetaMetaLeft   = core.MetaMetaLeft
	MetaMetaRight  = core.MetaMetaRight
)

// ParseKeyName converts a case-insensitive key name to a KeyName.
// Single characters a-z and 0-9 are valid key names.
func ParseKeyName(s string) (KeyName, error) {
	return core.ParseKeyName(s)
}
