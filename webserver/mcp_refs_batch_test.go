package webserver

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/mark3labs/mcp-go/mcp"
	"github.com/mark3labs/mcp-go/server"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/uiautodev/uiautodev/webserver/device"
)

// treeStubDevice adds a UI tree to the action stub so list_elements_on_screen
// runs without a real device.
type treeStubDevice struct {
	*actionStubDevice
	root *device.Node
}

func (d *treeStubDevice) GetUITree() (*device.Node, error) { return d.root, nil }
func (d *treeStubDevice) GetScreenSize() (int, int, error) { return 1080, 1920, nil }

func newTreeStubDevice() *treeStubDevice {
	return &treeStubDevice{
		actionStubDevice: newActionStubDevice(),
		root: &device.Node{
			Rect: device.Rect{Width: 1080, Height: 1920},
			Children: []device.Node{
				{
					TagName: "android.widget.Button",
					Rect:    device.Rect{X: 100, Y: 200, Width: 400, Height: 100},
					Props:   map[string]string{"text": "Sign in", "clickable": "true"},
				},
				{
					TagName: "android.widget.Switch",
					Rect:    device.Rect{X: 800, Y: 400, Width: 136, Height: 88},
					Props:   map[string]string{"label": "Wi-Fi", "clickable": "true"},
				},
			},
		},
	}
}

func TestMCPListElementsOnScreenRefs(t *testing.T) {
	stub := newTreeStubDevice()
	withMCPLocationDevice(t, stub)

	result, err := mcpListElementsOnScreenHandler(context.Background(), newMCPLocationRequest(map[string]any{
		"device_id": "x-test",
	}))
	require.NoError(t, err)
	text, ok := result.Content[0].(mcp.TextContent)
	require.True(t, ok, "unexpected content %T", result.Content[0])
	assert.Contains(t, text.Text, "@e1 Button text=\"Sign in\"")
	assert.Contains(t, text.Text, "@e2 Switch")

	result, err = mcpListElementsOnScreenHandler(context.Background(), newMCPLocationRequest(map[string]any{
		"device_id": "x-test", "format": "json",
	}))
	require.NoError(t, err)
	text, ok = result.Content[0].(mcp.TextContent)
	require.True(t, ok, "unexpected content %T", result.Content[0])
	var body struct {
		Elements []struct {
			device.ScreenElement
			Ref string `json:"ref"`
		} `json:"elements"`
	}
	require.NoError(t, json.Unmarshal([]byte(text.Text), &body))
	require.Len(t, body.Elements, 2)
	assert.Equal(t, "@e1", body.Elements[0].Ref)
	assert.Equal(t, "@e2", body.Elements[1].Ref)

	_, err = mcpDeviceTapHandler(context.Background(), newMCPLocationRequest(map[string]any{
		"device_id": "x-test", "ref": "@e1",
	}))
	require.NoError(t, err)
	assert.Equal(t, [][2]int{{300, 250}}, stub.taps)

	_, err = mcpLongPressHandler(context.Background(), newMCPLocationRequest(map[string]any{
		"device_id": "x-test", "ref": "@e2", "durationMs": 500.0,
	}))
	require.NoError(t, err)
	require.Len(t, stub.longPresses, 1)
	assert.Equal(t, stubLongPress{868, 444, 500}, stub.longPresses[0])
	assert.Empty(t, stub.swipes)

	_, err = mcpDragHandler(context.Background(), newMCPLocationRequest(map[string]any{
		"device_id": "x-test", "ref": "@e1", "x2": 20.0, "y2": 30.0,
	}))
	require.NoError(t, err)
	require.Len(t, stub.swipes, 1)
	assert.Equal(t, stubSwipe{300, 250, 20, 30, 600}, stub.swipes[0])
}

func TestMCPElementRefErrors(t *testing.T) {
	stub := newTreeStubDevice()
	withMCPLocationDevice(t, stub)
	mcpElementRefs.mu.Lock()
	delete(mcpElementRefs.elements, "x-test")
	mcpElementRefs.mu.Unlock()

	_, err := mcpDeviceTapHandler(context.Background(), newMCPLocationRequest(map[string]any{
		"device_id": "x-test", "ref": "@e9",
	}))
	require.ErrorContains(t, err, "unknown element ref")

	_, err = mcpDeviceTapHandler(context.Background(), newMCPLocationRequest(map[string]any{
		"device_id": "x-test",
	}))
	require.ErrorContains(t, err, "missing x/y or ref argument")

	_, err = mcpListElementsOnScreenHandler(context.Background(), newMCPLocationRequest(map[string]any{
		"device_id": "x-test",
	}))
	require.NoError(t, err)
	// A ref wins over coordinates so callers can pass both while debugging.
	_, err = mcpDeviceTapHandler(context.Background(), newMCPLocationRequest(map[string]any{
		"device_id": "x-test", "ref": "@e1", "x": 1.0, "y": 2.0,
	}))
	require.NoError(t, err)
	assert.Equal(t, [][2]int{{300, 250}}, stub.taps)
}

func TestMCPBatchStepParsing(t *testing.T) {
	step, err := parseMCPBatchStep(map[string]any{
		"tool":      "tap",
		"arguments": map[string]any{"ref": "@e3"},
		"delayMs":   250.0,
	})
	require.NoError(t, err)
	assert.Equal(t, "tap", step.Tool)
	assert.Equal(t, "@e3", step.Arguments["ref"])
	assert.Equal(t, 250, step.DelayMs)

	_, err = parseMCPBatchStep(map[string]any{"arguments": map[string]any{}})
	require.ErrorContains(t, err, "tool is required")

	_, err = parseMCPBatchStep("tap")
	require.ErrorContains(t, err, "expected an object")
}

func TestMCPBatchGuards(t *testing.T) {
	dispatcher := mcpToolDispatcher{gate: newMCPToolGate(), handlers: map[string]server.ToolHandlerFunc{"tap": nil}}

	_, err := dispatcher.dispatch(context.Background(), "s-1", mcpBatchStep{Tool: "batch_commands"})
	require.ErrorContains(t, err, "cannot run inside batch_commands")

	_, err = dispatcher.dispatch(context.Background(), "s-1", mcpBatchStep{Tool: "nope"})
	require.ErrorContains(t, err, "unknown tool")

	_, err = mcpBatchCommandsHandler(context.Background(), newMCPLocationRequest(map[string]any{
		"session_id": "s-1", "commands": []any{},
	}), dispatcher)
	require.ErrorContains(t, err, "commands must be a non-empty array")
}

func TestMCPBatchStepCannotSwitchSession(t *testing.T) {
	dispatcher := mcpToolDispatcher{gate: newMCPToolGate(), handlers: map[string]server.ToolHandlerFunc{"tap": nil}}
	_, err := dispatcher.dispatch(context.Background(), "s-1", mcpBatchStep{
		Tool:      "tap",
		Arguments: map[string]any{"session_id": "s-2"},
	})
	require.ErrorContains(t, err, "cannot use another session_id")
}

func TestMCPBatchDelayLimit(t *testing.T) {
	_, err := parseMCPBatchStep(map[string]any{
		"tool":    "tap",
		"delayMs": float64(mcpBatchMaxDelayMs + 1),
	})
	require.ErrorContains(t, err, "delayMs exceeds")

	_, err = mcpBatchCommandsHandler(context.Background(), newMCPLocationRequest(map[string]any{
		"session_id": "s-1",
		"delayMs":    float64(mcpBatchMaxDelayMs + 1),
		"commands":   []any{map[string]any{"tool": "tap"}},
	}), mcpToolDispatcher{gate: newMCPToolGate(), handlers: map[string]server.ToolHandlerFunc{"tap": nil}})
	require.ErrorContains(t, err, "delayMs exceeds")
}

func TestMCPBatchResultText(t *testing.T) {
	result := &mcp.CallToolResult{
		Content: []mcp.Content{
			mcp.TextContent{Type: "text", Text: "ok"},
			mcp.ImageContent{Type: "image", Data: "aGVsbG8=", MIMEType: "image/png"},
		},
	}
	text, failed := mcpResultText(result)
	assert.False(t, failed)
	assert.Contains(t, text, "ok")
	assert.Contains(t, text, "image content omitted")

	long := &mcp.CallToolResult{
		Content: []mcp.Content{mcp.TextContent{Type: "text", Text: strings.Repeat("x", mcpBatchMaxOutputBytes+100)}},
	}
	text, failed = mcpResultText(long)
	assert.False(t, failed)
	assert.Len(t, text, mcpBatchMaxOutputBytes+len("...[truncated]"))
	assert.True(t, strings.HasSuffix(text, "...[truncated]"))

	text, failed = mcpResultText(nil)
	assert.True(t, failed)
	assert.Empty(t, text)
}

func TestMCPRefRejectsNormalizedSpace(t *testing.T) {
	stub := newTreeStubDevice()
	withMCPLocationDevice(t, stub)
	_, err := mcpListElementsOnScreenHandler(context.Background(), newMCPLocationRequest(map[string]any{
		"device_id": "x-test",
	}))
	require.NoError(t, err)

	_, err = mcpDeviceTapHandler(context.Background(), newMCPLocationRequest(map[string]any{
		"device_id": "x-test", "ref": "@e1", "width": 500.0, "height": 1000.0,
	}))
	require.ErrorContains(t, err, "mutually exclusive")
	assert.Empty(t, stub.taps)

	_, err = mcpDragHandler(context.Background(), newMCPLocationRequest(map[string]any{
		"device_id": "x-test", "ref": "@e1", "x2": 10.0, "y2": 20.0, "width": 500.0, "height": 1000.0,
	}))
	require.ErrorContains(t, err, "mutually exclusive")
	assert.Empty(t, stub.swipes)
}
