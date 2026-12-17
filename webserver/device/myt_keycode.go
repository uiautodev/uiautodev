package device

// mytAndroidKeyCode maps a logical key name to an Android KeyEvent key code.
func mytAndroidKeyCode(keyName KeyName) (int, bool) {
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

var mytKeyCodes = map[KeyName]int{
	KeyHome: 3, KeyBack: 4, KeyMenu: 82, KeyRecents: 187, KeyPower: 26,
	KeyVolumeUp: 24, KeyVolumeDown: 25, KeyTab: 61, KeySpace: 62, KeyEnter: 66,
	KeyEscape: 111, KeyBackspace: 67, KeyDelete: 112, KeyCapsLock: 115,
	KeyPageUp: 92, KeyPageDown: 93, KeyInsert: 124, KeyDpadUp: 19, KeyDpadDown: 20,
	KeyDpadLeft: 21, KeyDpadRight: 22, KeyDpadCenter: 23, KeyComma: 55, KeyPeriod: 56,
	KeyMinus: 69, KeyEquals: 70, KeySemicolon: 74, KeyQuote: 75, KeySlash: 76,
	KeyBackslash: 73, KeyLeftBracket: 71, KeyRightBracket: 72, KeyBackquote: 68,
	KeyPlus: 81, KeyAt: 77,
}
