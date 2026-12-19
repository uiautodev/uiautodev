package device

import (
	"os"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// tinyPNGBase64 is a 1x1 transparent PNG used by the clipboard tests.
const tinyPNGBase64 = "iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAYAAAAfFcSJAAAADUlEQVR42mP8z8BQDwAEhQGAhKmMIQAAAABJRU5ErkJggg=="

func TestNormalizeClipboardContent(t *testing.T) {
	assert.Equal(t, ClipboardKindText, NormalizeClipboardContent(ClipboardContent{Text: "hi"}).Kind)
	assert.Equal(t, ClipboardKindImage, NormalizeClipboardContent(ClipboardContent{
		Image: &ClipboardImage{Mime: "image/png", Data: tinyPNGBase64},
	}).Kind)
	assert.Equal(t, ClipboardKindImage, NormalizeClipboardContent(ClipboardContent{
		Kind:  ClipboardKindImage,
		Image: &ClipboardImage{Mime: "image/png", Data: tinyPNGBase64},
	}).Kind)
}

func TestClipboardContentValidate(t *testing.T) {
	tests := []struct {
		name    string
		content ClipboardContent
		wantErr string
	}{
		{
			name:    "text",
			content: ClipboardContent{Kind: ClipboardKindText, Text: "hello 中文"},
		},
		{
			name:    "empty text",
			content: ClipboardContent{Kind: ClipboardKindText},
		},
		{
			name:    "text must not carry an image",
			content: ClipboardContent{Kind: ClipboardKindText, Image: &ClipboardImage{Mime: "image/png", Data: tinyPNGBase64}},
			wantErr: "must not carry an image",
		},
		{
			name:    "image",
			content: ClipboardContent{Kind: ClipboardKindImage, Image: &ClipboardImage{Mime: "image/png", Data: tinyPNGBase64}},
		},
		{
			name:    "image is missing",
			content: ClipboardContent{Kind: ClipboardKindImage},
			wantErr: "missing the image field",
		},
		{
			name:    "image mime must be an image",
			content: ClipboardContent{Kind: ClipboardKindImage, Image: &ClipboardImage{Mime: "text/plain", Data: tinyPNGBase64}},
			wantErr: "invalid image mime type",
		},
		{
			name:    "image data must be base64",
			content: ClipboardContent{Kind: ClipboardKindImage, Image: &ClipboardImage{Mime: "image/png", Data: "not base64!"}},
			wantErr: "not valid base64",
		},
		{
			name:    "image data must not be empty",
			content: ClipboardContent{Kind: ClipboardKindImage, Image: &ClipboardImage{Mime: "image/png", Data: ""}},
			wantErr: "image data is empty",
		},
		{
			name:    "image must stay below the size limit",
			content: ClipboardContent{Kind: ClipboardKindImage, Image: &ClipboardImage{Mime: "image/png", Data: strings.Repeat("A", (MaxClipboardImageBytes/3+1)*4)}},
			wantErr: "larger than",
		},
		{
			name:    "unknown kind",
			content: ClipboardContent{Kind: "video"},
			wantErr: "invalid clipboard kind",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := tt.content.Validate()
			if tt.wantErr == "" {
				assert.NoError(t, err)
				return
			}
			require.Error(t, err)
			assert.Contains(t, err.Error(), tt.wantErr)
		})
	}
}

// TestClipboardIntegration exercises the real device clipboard. It is skipped
// unless UIAUTODEV_TEST_DEVICE is set, e.g.
//
//	UIAUTODEV_TEST_DEVICE=a-emulator-5554 go test ./webserver/device -run TestClipboardIntegration -v
func TestClipboardIntegration(t *testing.T) {
	deviceID := os.Getenv("UIAUTODEV_TEST_DEVICE")
	if deviceID == "" {
		t.Skip("set UIAUTODEV_TEST_DEVICE to run the integration test")
	}
	dev, err := NewDevice(deviceID)
	if err != nil {
		t.Fatalf("new device: %v", err)
	}
	clipboard, ok := dev.Device.(ClipboardDevice)
	if !ok {
		t.Fatalf("%s does not support the clipboard", deviceID)
	}

	const text = "ghik clipboard 中文 🚀"
	if err := clipboard.WriteClipboard(ClipboardContent{Kind: ClipboardKindText, Text: text}); err != nil {
		t.Fatalf("write clipboard text: %v", err)
	}
	content, err := clipboard.ReadClipboard()
	if err != nil {
		t.Fatalf("read clipboard text: %v", err)
	}
	if content.Kind != ClipboardKindText || content.Text != text {
		t.Fatalf("text clipboard round-trip mismatch: got %+v, want %q", content, text)
	}

	image := ClipboardContent{
		Kind:  ClipboardKindImage,
		Image: &ClipboardImage{Mime: "image/png", Data: tinyPNGBase64},
	}
	if err := clipboard.WriteClipboard(image); err != nil {
		t.Skipf("image clipboard is not supported on %s: %v", deviceID, err)
	}
	content, err = clipboard.ReadClipboard()
	if err != nil {
		t.Fatalf("read clipboard image: %v", err)
	}
	if content.Kind != ClipboardKindImage {
		t.Fatalf("clipboard image round-trip mismatch: got kind %q, want image", content.Kind)
	}
	if content.Image == nil || content.Image.Mime != "image/png" || content.Image.Data != tinyPNGBase64 {
		t.Fatalf("clipboard image round-trip mismatch: got %+v", content.Image)
	}
}
