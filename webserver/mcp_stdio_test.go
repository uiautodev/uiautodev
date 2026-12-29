package webserver

import (
	"bufio"
	"context"
	"encoding/json"
	"io"
	"testing"

	"github.com/mark3labs/mcp-go/mcp"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestRunMCPStdio(t *testing.T) {
	useTempConfig(t)
	useSyntheticDevices(t)
	const deviceID = "a-stdio-test"
	presenceManagerInstance.ReleaseDevice(deviceID)
	t.Cleanup(func() { presenceManagerInstance.ReleaseDevice(deviceID) })

	stdinR, stdinW := io.Pipe()
	stdoutR, stdoutW := io.Pipe()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	done := make(chan error, 1)
	go func() {
		err := RunMCPStdio(ctx, MCPStdioConfig{
			DeviceAccess: newDeviceAccessFilter(nil, nil),
			Stdin:        stdinR,
			Stdout:       stdoutW,
		})
		stdoutW.Close()
		done <- err
	}()

	reader := bufio.NewReader(stdoutR)
	send := func(req map[string]any) map[string]any {
		t.Helper()
		data, err := json.Marshal(req)
		require.NoError(t, err)
		_, err = stdinW.Write(append(data, '\n'))
		require.NoError(t, err)
		line, err := reader.ReadBytes('\n')
		require.NoError(t, err)
		var resp map[string]any
		require.NoError(t, json.Unmarshal(line, &resp))
		return resp
	}

	initResp := send(map[string]any{
		"jsonrpc": "2.0",
		"id":      1,
		"method":  "initialize",
		"params": map[string]any{
			"protocolVersion": mcp.LATEST_LEGACY_PROTOCOL_VERSION,
			"capabilities":    map[string]any{},
			"clientInfo":      map[string]any{"name": "test", "version": "1.0.0"},
		},
	})
	require.Nil(t, initResp["error"], "initialize failed: %v", initResp)

	listResp := send(map[string]any{
		"jsonrpc": "2.0",
		"id":      2,
		"method":  "tools/list",
	})
	require.Nil(t, listResp["error"], "tools/list failed: %v", listResp)
	result, ok := listResp["result"].(map[string]any)
	require.True(t, ok)
	tools, ok := result["tools"].([]any)
	require.True(t, ok)
	names := make(map[string]bool, len(tools))
	for _, tool := range tools {
		names[tool.(map[string]any)["name"].(string)] = true
	}
	assert.True(t, names["list_available_devices"])
	assert.True(t, names["acquire_device"])
	assert.True(t, names["screenshot"])

	devicesResp := send(map[string]any{
		"jsonrpc": "2.0",
		"id":      3,
		"method":  "tools/call",
		"params":  map[string]any{"name": "list_available_devices", "arguments": map[string]any{}},
	})
	require.Nil(t, devicesResp["error"], "list_available_devices failed: %v", devicesResp)
	devicesResult := devicesResp["result"].(map[string]any)
	assert.NotEqual(t, true, devicesResult["isError"])
	content, ok := devicesResult["content"].([]any)
	require.True(t, ok)
	require.NotEmpty(t, content)
	devicesText, ok := content[0].(map[string]any)["text"].(string)
	require.True(t, ok)
	assert.Contains(t, devicesText, "device_id", "the stdio server lists visible devices")

	acquireResp := send(map[string]any{
		"jsonrpc": "2.0",
		"id":      4,
		"method":  "tools/call",
		"params": map[string]any{
			"name": "acquire_device",
			"arguments": map[string]any{
				argDeviceID: deviceID,
				argMode:     string(AccessModeReadOnly),
			},
		},
	})
	require.Nil(t, acquireResp["error"], "acquire_device failed: %v", acquireResp)
	acquireResult := acquireResp["result"].(map[string]any)
	require.NotEqual(t, true, acquireResult["isError"], "acquire_device returned error: %v", acquireResult)
	acquireText := acquireResult["content"].([]any)[0].(map[string]any)["text"].(string)
	var occupancy map[string]any
	require.NoError(t, json.Unmarshal([]byte(acquireText), &occupancy))
	require.NotEmpty(t, occupancy["session_id"])

	require.NoError(t, stdinW.Close())
	require.NoError(t, <-done)
}
