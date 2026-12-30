package webserver

import (
	"context"
	"errors"
	"testing"

	"github.com/mark3labs/mcp-go/mcp"
	"github.com/mark3labs/mcp-go/server"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func batchNoopHandler(context.Context, mcp.CallToolRequest) (*mcp.CallToolResult, error) {
	return mcp.NewToolResultText("ok"), nil
}

func newBatchTestDispatcher(handlers map[string]server.ToolHandlerFunc) mcpToolDispatcher {
	gate := newMCPToolGate()
	gate.register(mcp.NewTool("batch_commands"))
	for name := range handlers {
		if name == "list_elements_on_screen" {
			gate.register(mcp.NewTool(name, mcp.WithReadOnlyHintAnnotation(true)))
			continue
		}
		gate.register(mcp.NewTool(name))
	}
	return mcpToolDispatcher{gate: gate, handlers: handlers}
}

func acquireBatchTestSession(t *testing.T, deviceID string, mode DeviceAccessMode) (*requestIdentity, Occupancy) {
	t.Helper()
	useTempConfig(t)
	useSyntheticDevices(t)
	presenceManagerInstance.ReleaseDevice(deviceID)
	t.Cleanup(func() { presenceManagerInstance.ReleaseDevice(deviceID) })

	identity := testMCPIdentity("mcp:batch-"+deviceID, "sess-batch-"+deviceID)
	occ, perr := presenceManagerInstance.Acquire(deviceID, *identity, mode, false, "ip", "ua")
	require.Nil(t, perr)
	require.NotEmpty(t, occ.SessionID)
	return identity, occ
}

func callBatchCommands(ctx context.Context, dispatcher mcpToolDispatcher, args map[string]any) (*mcp.CallToolResult, error) {
	req := mcp.CallToolRequest{Params: mcp.CallToolParams{Name: "batch_commands", Arguments: args}}
	handler := dispatcher.gate.middleware()(func(ctx context.Context, req mcp.CallToolRequest) (*mcp.CallToolResult, error) {
		return mcpBatchCommandsHandler(ctx, req, dispatcher)
	})
	return handler(ctx, req)
}

func TestMCPBatchCommandsRunsStepsInOrderWithSession(t *testing.T) {
	identity, occ := acquireBatchTestSession(t, "x-batch-order", AccessModeControl)

	var calls []string
	var sessions []string
	var tapX, tapY float64
	handlers := map[string]server.ToolHandlerFunc{
		"tap": func(_ context.Context, req mcp.CallToolRequest) (*mcp.CallToolResult, error) {
			calls = append(calls, "tap")
			sessions = append(sessions, req.GetArguments()[argSessionID].(string))
			tapX, _ = req.GetArguments()["x"].(float64)
			tapY, _ = req.GetArguments()["y"].(float64)
			return mcp.NewToolResultText("tapped"), nil
		},
		"list_elements_on_screen": func(_ context.Context, req mcp.CallToolRequest) (*mcp.CallToolResult, error) {
			calls = append(calls, "list")
			sessions = append(sessions, req.GetArguments()[argSessionID].(string))
			return mcp.NewToolResultText("@e1 Button"), nil
		},
	}
	dispatcher := newBatchTestDispatcher(handlers)

	result, err := callBatchCommands(mcpContextWithTestIdentity(identity), dispatcher, map[string]any{
		argSessionID: occ.SessionID,
		"commands": []any{
			map[string]any{"tool": "tap", "arguments": map[string]any{"x": 10.0, "y": 20.0}},
			map[string]any{"tool": "list_elements_on_screen"},
		},
	})
	require.NoError(t, err)
	require.NotNil(t, result)
	assert.False(t, result.IsError)
	assert.Equal(t, []string{"tap", "list"}, calls)
	assert.Equal(t, []string{occ.SessionID, occ.SessionID}, sessions)
	assert.Equal(t, 10.0, tapX)
	assert.Equal(t, 20.0, tapY)

	data := mcpResultJSON(t, result)
	assert.Equal(t, float64(2), data["completed"])
	results, ok := data["results"].([]any)
	require.True(t, ok)
	require.Len(t, results, 2)
	first, ok := results[0].(map[string]any)
	require.True(t, ok)
	assert.Equal(t, "tap", first["tool"])
	assert.Equal(t, "tapped", first["output"])
	second, ok := results[1].(map[string]any)
	require.True(t, ok)
	assert.Equal(t, "list_elements_on_screen", second["tool"])
	assert.Equal(t, "@e1 Button", second["output"])
}

func TestMCPBatchCommandsValidatesAllStepsBeforeExecuting(t *testing.T) {
	identity, occ := acquireBatchTestSession(t, "x-batch-invalid", AccessModeControl)

	cases := []struct {
		name    string
		second  any
		wantErr string
	}{
		{
			name:    "unknown tool",
			second:  map[string]any{"tool": "nope"},
			wantErr: "unknown tool",
		},
		{
			name:    "nested batch",
			second:  map[string]any{"tool": "batch_commands"},
			wantErr: "cannot run inside batch_commands",
		},
		{
			name:    "acquire_device",
			second:  map[string]any{"tool": "acquire_device", "arguments": map[string]any{argDeviceID: "x-batch-invalid"}},
			wantErr: "cannot run inside batch_commands",
		},
		{
			name:    "release_device",
			second:  map[string]any{"tool": "release_device", "arguments": map[string]any{argSessionID: occ.SessionID}},
			wantErr: "cannot run inside batch_commands",
		},
		{
			name:    "list_devices",
			second:  map[string]any{"tool": "list_devices"},
			wantErr: "cannot run inside batch_commands",
		},
		{
			name:    "list_available_devices",
			second:  map[string]any{"tool": "list_available_devices"},
			wantErr: "cannot run inside batch_commands",
		},
		{
			name:    "missing tool",
			second:  map[string]any{"arguments": map[string]any{}},
			wantErr: "tool is required",
		},
		{
			name:    "not an object",
			second:  "tap",
			wantErr: "expected an object",
		},
		{
			name:    "different session",
			second:  map[string]any{"tool": "tap", "arguments": map[string]any{argSessionID: "s-other"}},
			wantErr: "cannot use another session_id",
		},
		{
			name:    "delay too large",
			second:  map[string]any{"tool": "tap", "delayMs": float64(mcpBatchMaxDelayMs + 1)},
			wantErr: "delayMs exceeds",
		},
	}

	for _, tt := range cases {
		t.Run(tt.name, func(t *testing.T) {
			executed := 0
			tapHandler := func(context.Context, mcp.CallToolRequest) (*mcp.CallToolResult, error) {
				executed++
				return mcp.NewToolResultText("ok"), nil
			}
			handlers := map[string]server.ToolHandlerFunc{
				"tap":                    tapHandler,
				"batch_commands":         batchNoopHandler,
				"acquire_device":         batchNoopHandler,
				"release_device":         batchNoopHandler,
				"list_devices":           batchNoopHandler,
				"list_available_devices": batchNoopHandler,
			}
			dispatcher := newBatchTestDispatcher(handlers)

			result, err := callBatchCommands(mcpContextWithTestIdentity(identity), dispatcher, map[string]any{
				argSessionID: occ.SessionID,
				"commands": []any{
					map[string]any{"tool": "tap"},
					tt.second,
				},
			})
			require.Error(t, err)
			assert.Contains(t, err.Error(), tt.wantErr)
			assert.Contains(t, err.Error(), "command 2")
			assert.Nil(t, result)
			assert.Equal(t, 0, executed, "the first step must not run when a later step is invalid")
		})
	}
}

func TestMCPBatchCommandsStopsAtFirstFailure(t *testing.T) {
	identity, occ := acquireBatchTestSession(t, "x-batch-fail", AccessModeControl)

	cases := []struct {
		name    string
		failing server.ToolHandlerFunc
		wantMsg string
	}{
		{
			name: "tool error result",
			failing: func(context.Context, mcp.CallToolRequest) (*mcp.CallToolResult, error) {
				return mcp.NewToolResultError("widget missing"), nil
			},
			wantMsg: "widget missing",
		},
		{
			name: "handler error",
			failing: func(context.Context, mcp.CallToolRequest) (*mcp.CallToolResult, error) {
				return nil, errors.New("device offline")
			},
			wantMsg: "device offline",
		},
	}
	for _, tt := range cases {
		t.Run(tt.name, func(t *testing.T) {
			var calls []string
			handlers := map[string]server.ToolHandlerFunc{
				"tap": func(context.Context, mcp.CallToolRequest) (*mcp.CallToolResult, error) {
					calls = append(calls, "tap")
					return mcp.NewToolResultText("tapped"), nil
				},
				"drag": func(ctx context.Context, req mcp.CallToolRequest) (*mcp.CallToolResult, error) {
					calls = append(calls, "drag")
					return tt.failing(ctx, req)
				},
				"swipe": func(context.Context, mcp.CallToolRequest) (*mcp.CallToolResult, error) {
					calls = append(calls, "swipe")
					return mcp.NewToolResultText("swiped"), nil
				},
			}
			dispatcher := newBatchTestDispatcher(handlers)
			result, err := callBatchCommands(mcpContextWithTestIdentity(identity), dispatcher, map[string]any{
				argSessionID: occ.SessionID,
				"commands": []any{
					map[string]any{"tool": "tap"},
					map[string]any{"tool": "drag"},
					map[string]any{"tool": "swipe"},
				},
			})
			require.NoError(t, err)
			require.NotNil(t, result)
			assert.True(t, result.IsError)
			assert.Equal(t, []string{"tap", "drag"}, calls)

			data := mcpResultJSON(t, result)
			assert.Equal(t, float64(1), data["completed"])
			assert.Equal(t, float64(2), data["failed_step"])
			assert.Contains(t, data["error"], tt.wantMsg)
			results, ok := data["results"].([]any)
			require.True(t, ok)
			require.Len(t, results, 2)
			failed, ok := results[1].(map[string]any)
			require.True(t, ok)
			assert.Equal(t, true, failed["is_error"])
			assert.Contains(t, failed["output"], tt.wantMsg)
		})
	}
}

func TestMCPBatchCommandsRejectsReadonlySession(t *testing.T) {
	identity, occ := acquireBatchTestSession(t, "x-batch-readonly", AccessModeReadOnly)

	executed := 0
	handlers := map[string]server.ToolHandlerFunc{
		"tap": func(context.Context, mcp.CallToolRequest) (*mcp.CallToolResult, error) {
			executed++
			return mcp.NewToolResultText("tapped"), nil
		},
	}
	dispatcher := newBatchTestDispatcher(handlers)

	result, err := callBatchCommands(mcpContextWithTestIdentity(identity), dispatcher, map[string]any{
		argSessionID: occ.SessionID,
		"commands": []any{
			map[string]any{"tool": "tap"},
		},
	})
	require.NoError(t, err)
	require.NotNil(t, result)
	assert.True(t, result.IsError)
	text, ok := result.Content[0].(mcp.TextContent)
	require.True(t, ok)
	assert.Contains(t, text.Text, "readonly")
	assert.Equal(t, 0, executed)
}
