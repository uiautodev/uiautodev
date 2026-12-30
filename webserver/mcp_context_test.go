package webserver

import (
	"context"
	"image"
	"testing"
	"time"

	"github.com/mark3labs/mcp-go/mcp"
	"github.com/stretchr/testify/require"

	"github.com/uiautodev/uiautodev/webserver/device"
)

type stubContextDevice struct {
	device.Device
	screenshotCanceled chan struct{}
}

func (s *stubContextDevice) GetScreenSizeContext(context.Context) (int, int, error) {
	return 1080, 1920, nil
}

func (s *stubContextDevice) TapContext(context.Context, int, int) error { return nil }

func (s *stubContextDevice) LongPressContext(context.Context, int, int, int) error { return nil }

func (s *stubContextDevice) SwipeContext(context.Context, int, int, int, int, int) error {
	return nil
}

func (s *stubContextDevice) InputTextContext(context.Context, string) error { return nil }

func (s *stubContextDevice) ClearTextContext(context.Context) error { return nil }

func (s *stubContextDevice) PressKeyContext(context.Context, device.KeyName, device.MetaState) error {
	return nil
}

func (s *stubContextDevice) ScreenshotContext(ctx context.Context) (image.Image, error) {
	<-ctx.Done()
	close(s.screenshotCanceled)
	return nil, ctx.Err()
}

func (s *stubContextDevice) GetUITreeContext(ctx context.Context) (*device.Node, error) {
	return nil, ctx.Err()
}

func TestMCPScreenshotHandlerPropagatesContextToDevice(t *testing.T) {
	stub := &stubContextDevice{screenshotCanceled: make(chan struct{})}
	device.RegisterRemoteDeviceResolver(func(deviceID string) (device.Device, bool) {
		return stub, deviceID == "x-test"
	})
	t.Cleanup(func() { device.RegisterRemoteDeviceResolver(nil) })

	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Millisecond)
	defer cancel()
	req := mcp.CallToolRequest{
		Params: mcp.CallToolParams{Arguments: map[string]any{argDeviceID: "x-test"}},
	}
	_, err := mcpScreenshotHandler(ctx, req)
	require.Error(t, err)
	select {
	case <-stub.screenshotCanceled:
	case <-time.After(time.Second):
		t.Fatal("device operation context was not canceled")
	}
}
