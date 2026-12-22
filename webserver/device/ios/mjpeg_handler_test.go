package ios

import (
	"bytes"
	"context"
	"errors"
	"image"
	"image/color"
	"image/jpeg"
	"image/png"
	"strconv"
	"strings"
	"testing"
)

func tinyTestPNG(t *testing.T) []byte {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, 2, 2))
	img.Set(0, 0, color.RGBA{R: 255, A: 255})
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		t.Fatalf("encode png: %v", err)
	}
	return buf.Bytes()
}

func TestEncodeMJPEGFrame(t *testing.T) {
	frame, err := encodeMJPEGFrame(tinyTestPNG(t))
	if err != nil {
		t.Fatalf("encodeMJPEGFrame: %v", err)
	}
	if !strings.HasPrefix(string(frame), "--BoundaryString\r\n") {
		t.Fatalf("frame missing boundary: %q", frame[:min(len(frame), 40)])
	}
	headerEnd := bytes.Index(frame, []byte("\r\n\r\n"))
	if headerEnd < 0 {
		t.Fatal("frame missing header terminator")
	}
	header := string(frame[:headerEnd])
	var length int
	found := false
	for _, line := range strings.Split(header, "\r\n") {
		if value, ok := strings.CutPrefix(line, "Content-Length: "); ok {
			length, err = strconv.Atoi(value)
			if err != nil {
				t.Fatalf("parse Content-Length from %q: %v", header, err)
			}
			found = true
			break
		}
	}
	if !found {
		t.Fatalf("Content-Length header missing from %q", header)
	}
	bodyStart := headerEnd + 4
	bodyEnd := len(frame) - len(mjpegFrameFooter)
	if bodyEnd-bodyStart != length {
		t.Fatalf("Content-Length = %d, body = %d", length, bodyEnd-bodyStart)
	}
	if _, err := jpeg.Decode(bytes.NewReader(frame[bodyStart:bodyEnd])); err != nil {
		t.Fatalf("decode frame jpeg: %v", err)
	}
}

func TestEncodeMJPEGFrameInvalidPNG(t *testing.T) {
	if _, err := encodeMJPEGFrame([]byte("not a png")); err == nil {
		t.Fatal("expected decode error")
	}
}

func TestStreamMJPEGWritesFramesUntilCanceled(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	pngBytes := tinyTestPNG(t)
	captures := 0
	flushes := 0
	var out bytes.Buffer
	err := streamMJPEG(ctx, &out, func() ([]byte, error) {
		captures++
		if captures == 2 {
			cancel()
		}
		return pngBytes, nil
	}, func() { flushes++ })
	if err != nil {
		t.Fatalf("streamMJPEG: %v", err)
	}
	if captures != 2 || flushes != 2 {
		t.Fatalf("captures=%d flushes=%d, want 2 and 2", captures, flushes)
	}
	if got := bytes.Count(out.Bytes(), []byte("--BoundaryString")); got != 2 {
		t.Fatalf("wrote %d frames, want 2", got)
	}
}

func TestStreamMJPEGStopsWhenContextAlreadyCanceled(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	called := false
	err := streamMJPEG(ctx, &bytes.Buffer{}, func() ([]byte, error) {
		called = true
		return nil, errors.New("should not be called")
	}, nil)
	if err != nil {
		t.Fatalf("streamMJPEG: %v", err)
	}
	if called {
		t.Fatal("capture should not run for a canceled context")
	}
}

func TestStreamMJPEGPropagatesCaptureError(t *testing.T) {
	err := streamMJPEG(context.Background(), &bytes.Buffer{}, func() ([]byte, error) {
		return nil, errors.New("boom")
	}, nil)
	if err == nil || !strings.Contains(err.Error(), "capture MJPEG frame") {
		t.Fatalf("streamMJPEG error = %v, want capture error", err)
	}
}
