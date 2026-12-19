package core

import (
	"encoding/base64"
	"errors"
	"fmt"
	"strings"
)

// ClipboardKind identifies the type of content held by the device clipboard.
type ClipboardKind string

const (
	// ClipboardKindText is a text entry.
	ClipboardKindText ClipboardKind = "text"
	// ClipboardKindImage is an image entry.
	ClipboardKindImage ClipboardKind = "image"
)

// Valid reports whether the kind is one of the supported clipboard kinds.
func (k ClipboardKind) Valid() bool {
	return k == ClipboardKindText || k == ClipboardKindImage
}

// MaxClipboardImageBytes bounds the decoded image size accepted by the API.
const MaxClipboardImageBytes = 10 << 20

// ClipboardImage is an image entry of the device clipboard. Data is standard
// base64 so the API stays JSON.
type ClipboardImage struct {
	Mime string `json:"mime" example:"image/png"`
	Data string `json:"data" example:"aGVsbG8="`
}

// ClipboardContent is a clipboard read or write payload. Text and image share
// one shape with a kind discriminator so new kinds can be added without
// breaking the API.
type ClipboardContent struct {
	Kind  ClipboardKind   `json:"kind"`
	Text  string          `json:"text,omitempty" example:"hello world"`
	Image *ClipboardImage `json:"image,omitempty"`
}

// NormalizeClipboardContent fills in the kind when a client omits it, so
// {"text": "..."} keeps working while {"kind": "image", ...} is explicit.
func NormalizeClipboardContent(content ClipboardContent) ClipboardContent {
	if content.Kind == "" {
		if content.Image != nil {
			content.Kind = ClipboardKindImage
		} else {
			content.Kind = ClipboardKindText
		}
	}
	return content
}

// Validate reports whether the content can be sent to a device. The decoded
// image size is bounded because the payload travels as base64 JSON.
func (c ClipboardContent) Validate() error {
	switch c.Kind {
	case ClipboardKindText:
		if c.Image != nil {
			return errors.New("text clipboard content must not carry an image")
		}
		return nil
	case ClipboardKindImage:
		if c.Image == nil {
			return errors.New("image clipboard content is missing the image field")
		}
		if !strings.HasPrefix(c.Image.Mime, "image/") {
			return fmt.Errorf("invalid image mime type %q", c.Image.Mime)
		}
		decoded, err := base64.StdEncoding.DecodeString(c.Image.Data)
		if err != nil {
			return errors.New("image data is not valid base64")
		}
		if len(decoded) == 0 {
			return errors.New("image data is empty")
		}
		if len(decoded) > MaxClipboardImageBytes {
			return fmt.Errorf("image is larger than %d MB", MaxClipboardImageBytes>>20)
		}
		return nil
	default:
		return fmt.Errorf("invalid clipboard kind %q", c.Kind)
	}
}

// ErrClipboardImageUnsupported is returned when a device can only read and
// write clipboard text, so the API can answer 400 instead of 500.
var ErrClipboardImageUnsupported = errors.New("this device does not support clipboard images")

// ClipboardTimeoutMs covers the JVM/testhelper startup and, for writes, the
// clipboard service confirmation. Both take several seconds on a device that
// is busy streaming.
const ClipboardTimeoutMs = 30000
