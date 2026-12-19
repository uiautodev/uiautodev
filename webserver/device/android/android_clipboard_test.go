package android

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestParseYadbClipboard(t *testing.T) {
	tests := []struct {
		name   string
		output string
		want   string
	}{
		{name: "text with trailing newline", output: "hello world\n", want: "hello world"},
		{name: "crlf newline", output: "hello\r\n", want: "hello"},
		{name: "multiline keeps inner newlines", output: "line1\nline2\n", want: "line1\nline2"},
		{name: "null means empty", output: "null\n", want: ""},
		{name: "empty output", output: "", want: ""},
		{name: "keeps surrounding spaces", output: "  hi  \n", want: "  hi  "},
		{name: "unicode and emoji", output: "中文 🚀\n", want: "中文 🚀"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			assert.Equal(t, tt.want, parseYadbClipboard(tt.output))
		})
	}
}

func TestYadbError(t *testing.T) {
	assert.NoError(t, yadbError("hello\n"))
	assert.NoError(t, yadbError("null\n"))
	assert.Error(t, yadbError("MainException: java.lang.NullPointerException\n"))
	assert.Error(t, yadbError("Invalid argument\n"))
}

func TestParseClipboardHelperOutput(t *testing.T) {
	tests := []struct {
		name   string
		output string
		want   helperClip
	}{
		{
			name:   "empty clipboard",
			output: "empty\n",
			want:   helperClip{Kind: "empty"},
		},
		{
			name:   "image uri with mime",
			output: "uri:content://media/external/images/media/42\nmime:image/jpeg\n",
			want:   helperClip{Kind: "uri", URI: "content://media/external/images/media/42", Mime: "image/jpeg"},
		},
		{
			name:   "image uri without mime falls back to png",
			output: "uri:content://example/image\n",
			want:   helperClip{Kind: "uri", URI: "content://example/image", Mime: "image/png"},
		},
		{
			name:   "crlf from the device shell",
			output: "uri:content://example/image\r\nmime:image/png\r\n",
			want:   helperClip{Kind: "uri", URI: "content://example/image", Mime: "image/png"},
		},
		{
			name:   "text",
			output: "text:hello\n",
			want:   helperClip{Kind: "text", Text: "hello"},
		},
		{
			name:   "text with newlines",
			output: "text:line1\nline2\n",
			want:   helperClip{Kind: "text", Text: "line1\nline2"},
		},
		{
			name:   "unexpected output",
			output: "MainException: boom\n",
			want:   helperClip{Kind: "other"},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			assert.Equal(t, tt.want, parseClipboardHelperOutput(tt.output))
		})
	}
}

func TestParseMediaStoreID(t *testing.T) {
	id, ok := parseMediaStoreID("Row: 0 _id=1000000024, _display_name=clipboard.png\n")
	require.True(t, ok)
	assert.Equal(t, int64(1000000024), id)

	id, ok = parseMediaStoreID("Row: 0 _id=7\nRow: 1 _id=3\n")
	require.True(t, ok)
	assert.Equal(t, int64(7), id)

	_, ok = parseMediaStoreID("No result found.")
	assert.False(t, ok)

	_, ok = parseMediaStoreID("Row: 0 _display_name=clipboard.png")
	assert.False(t, ok)
}

func TestClipboardImageExt(t *testing.T) {
	assert.Equal(t, "png", clipboardImageExt("image/png"))
	assert.Equal(t, "jpg", clipboardImageExt("image/jpeg"))
	assert.Equal(t, "jpg", clipboardImageExt("image/jpg"))
	assert.Equal(t, "webp", clipboardImageExt("image/webp"))
	assert.Equal(t, "gif", clipboardImageExt("image/gif"))
	assert.Equal(t, "bmp", clipboardImageExt("image/bmp"))
	assert.Equal(t, "png", clipboardImageExt("image/avif"))
	assert.Equal(t, "png", clipboardImageExt("IMAGE/PNG; charset=binary"))
}
