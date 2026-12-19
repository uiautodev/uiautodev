package android

import (
	"io"
	"strings"
	"testing"
)

// TestDiscardingReaderDropsInput makes sure a read-only session can read the
// websocket without forwarding anything to the scrcpy control socket.
func TestDiscardingReaderDropsInput(t *testing.T) {
	reader := &discardingReader{r: strings.NewReader("tap 10 20")}
	buf := make([]byte, 32)
	n, err := reader.Read(buf)
	if err != nil && err != io.EOF {
		t.Fatalf("read failed: %v", err)
	}
	if n == 0 {
		t.Fatalf("expected to consume the input")
	}
	for _, b := range buf[:n] {
		if b != 0 {
			t.Fatalf("input leaked into the buffer sent to the device: %q", buf[:n])
		}
	}
}
