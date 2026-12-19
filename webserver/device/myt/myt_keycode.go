package myt

import (
	"github.com/uiautodev/uiautodev/webserver/device/internal/core"
)

// mytAndroidKeyCode maps a logical key name to an Android KeyEvent key code.
func mytAndroidKeyCode(keyName core.KeyName) (int, bool) {
	if code, ok := mytKeyCodes[keyName]; ok {
		return code, true
	}
	if len(keyName) == 1 {
		c := keyName[0]
		if c >= 'a' && c <= 'z' {
			return int(c-'a') + 29, true
		}
		if c >= '0' && c <= '9' {
			return int(c-'0') + 7, true
		}
	}
	return 0, false
}

var mytKeyCodes = map[core.KeyName]int{
	core.KeyHome: 3, core.KeyBack: 4, core.KeyMenu: 82, core.KeyRecents: 187, core.KeyPower: 26,
	core.KeyVolumeUp: 24, core.KeyVolumeDown: 25, core.KeyTab: 61, core.KeySpace: 62, core.KeyEnter: 66,
	core.KeyEscape: 111, core.KeyBackspace: 67, core.KeyDelete: 112, core.KeyCapsLock: 115,
	core.KeyPageUp: 92, core.KeyPageDown: 93, core.KeyInsert: 124, core.KeyDpadUp: 19, core.KeyDpadDown: 20,
	core.KeyDpadLeft: 21, core.KeyDpadRight: 22, core.KeyDpadCenter: 23, core.KeyComma: 55, core.KeyPeriod: 56,
	core.KeyMinus: 69, core.KeyEquals: 70, core.KeySemicolon: 74, core.KeyQuote: 75, core.KeySlash: 76,
	core.KeyBackslash: 73, core.KeyLeftBracket: 71, core.KeyRightBracket: 72, core.KeyBackquote: 68,
	core.KeyPlus: 81, core.KeyAt: 77,
}
