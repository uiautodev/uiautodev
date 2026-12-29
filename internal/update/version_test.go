package update

import (
	"testing"

	"github.com/stretchr/testify/assert"
)

func TestNormalizeVersion(t *testing.T) {
	tests := []struct {
		in   string
		want string
	}{
		{"1.0.4", "1.0.4"},
		{"v1.0.4", "v1.0.4"},
		{"1.0.4-2-gabc123", "1.0.4"},
		{"1.0.4-2-gabc123-dirty", "1.0.4"},
		{"v1.0.4-2-gabc123", "v1.0.4"},
		{"v1.0.4-2-gabc123-dirty", "v1.0.4"},
		{"1.0.4-dirty", "1.0.4"},
		{"1.27.0-5-gfe513bb-dirty", "1.27.0"},
		{"1.0.0-beta", "1.0.0-beta"},
		// Registry tags are versioned independently of the app and must not be
		// reinterpreted as app versions.
		{"npm-0.7.0", "npm-0.7.0"},
		{"npm-0.7.0-3-gabc123", "npm-0.7.0"},
		{"build-2024", "build-2024"},
		{"  1.0.4-2-gabc123  ", "1.0.4"},
		{"", ""},
	}
	for _, tc := range tests {
		assert.Equal(t, tc.want, NormalizeVersion(tc.in), "normalize %q", tc.in)
	}
}

func TestIsDevVersion(t *testing.T) {
	tests := []struct {
		in   string
		want bool
	}{
		{"1.0.4", false},
		{"v1.27.0", false},
		{"1.0.4-2-gabc123", true},
		{"1.27.0-5-gfe513bb-dirty", true},
		{"1.0.4-dirty", true},
		{"npm-0.7.0", true},
		{"dev", true},
		// The 0.0.0-dev sentinel of a build without git metadata stays a release
		// so such builds can still see updates above 0.0.0.
		{"0.0.0-dev", false},
	}
	for _, tc := range tests {
		assert.Equal(t, tc.want, isDevVersion(tc.in), "dev %q", tc.in)
	}
}
