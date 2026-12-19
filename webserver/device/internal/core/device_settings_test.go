package core

import "testing"

func TestNormalizeLanguage(t *testing.T) {
	tests := []struct {
		in   string
		want string
		ok   bool
	}{
		{"zh-CN", "zh-CN", true},
		{" en-US ", "en-US", true},
		{"zh_CN", "zh-CN", true},
		{"zh-Hans-CN", "zh-Hans-CN", true},
		{"", "", false},
		{"z", "", false},
		{"zh--CN", "", false},
		{"zh-CN;rm -rf /", "", false},
	}
	for _, tt := range tests {
		got, err := NormalizeLanguage(tt.in)
		if tt.ok {
			if err != nil || got != tt.want {
				t.Errorf("NormalizeLanguage(%q) = %q, %v; want %q", tt.in, got, err, tt.want)
			}
			continue
		}
		if err == nil {
			t.Errorf("NormalizeLanguage(%q) = %q, want error", tt.in, got)
		}
	}
}

func TestNormalizeCountry(t *testing.T) {
	for _, tt := range []struct {
		in   string
		want string
		ok   bool
	}{
		{"CN", "CN", true},
		{" us ", "US", true},
		{"C1", "", false},
		{"CHN", "", false},
		{"", "", false},
		{"CN;id", "", false},
	} {
		got, err := NormalizeCountry(tt.in)
		if tt.ok {
			if err != nil || got != tt.want {
				t.Errorf("NormalizeCountry(%q) = %q, %v; want %q", tt.in, got, err, tt.want)
			}
			continue
		}
		if err == nil {
			t.Errorf("NormalizeCountry(%q) = %q, want error", tt.in, got)
		}
	}
}

func TestNormalizeTimezone(t *testing.T) {
	for _, tt := range []struct {
		in   string
		want string
		ok   bool
	}{
		{"Asia/Shanghai", "Asia/Shanghai", true},
		{" UTC ", "UTC", true},
		{"Etc/GMT+8", "Etc/GMT+8", true},
		{"America/Argentina/Buenos_Aires", "America/Argentina/Buenos_Aires", true},
		{"", "", false},
		{"../Asia/Shanghai", "", false},
		{"Asia/Shanghai;id", "", false},
	} {
		got, err := NormalizeTimezone(tt.in)
		if tt.ok {
			if err != nil || got != tt.want {
				t.Errorf("NormalizeTimezone(%q) = %q, %v; want %q", tt.in, got, err, tt.want)
			}
			continue
		}
		if err == nil {
			t.Errorf("NormalizeTimezone(%q) = %q, want error", tt.in, got)
		}
	}
}
