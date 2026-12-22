package core

import "testing"

func TestValidateOpenURL(t *testing.T) {
	for _, raw := range []string{
		"http://example.com",
		"https://example.com",
		"https://example.com/path?a=1&b=2#frag",
		"HTTP://EXAMPLE.COM",
		"  https://example.com/path  ",
		"http://192.0.2.10:8080/path",
	} {
		if err := ValidateOpenURL(raw); err != nil {
			t.Errorf("ValidateOpenURL(%q) = %v, want nil", raw, err)
		}
	}

	for _, raw := range []string{
		"",
		"   ",
		"example.com",
		"//example.com",
		"ftp://example.com/file",
		"javascript:alert(1)",
		"file:///etc/passwd",
		"mailto:user@example.com",
		"https:///missing-host",
		"http://:8080/path",
		"https://exa mple.com",
		"http://[::1",
	} {
		if err := ValidateOpenURL(raw); err == nil {
			t.Errorf("ValidateOpenURL(%q) = nil, want error", raw)
		}
	}
}
