package harmony

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/uiautodev/uiautodev/webserver/device/internal/core"
)

const tinyPNGBase64 = "iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAYAAAAfFcSJAAAADUlEQVR42mP8z8BQDwAEhQGAhKmMIQAAAABJRU5ErkJggg=="

func TestHarmonyClipboardRejectsImages(t *testing.T) {
	d := &HarmonyOSDevice{}
	err := d.WriteClipboard(core.ClipboardContent{
		Kind:  core.ClipboardKindImage,
		Image: &core.ClipboardImage{Mime: "image/png", Data: tinyPNGBase64},
	})
	require.Error(t, err)
	assert.ErrorIs(t, err, core.ErrClipboardImageUnsupported)
}

// TestClipboardIntegration exercises the real device clipboard. It is skipped
// unless UIAUTODEV_TEST_DEVICE is set, e.g.
//
//	UIAUTODEV_TEST_DEVICE=a-emulator-5554 go test ./webserver/device -run TestClipboardIntegration -v
