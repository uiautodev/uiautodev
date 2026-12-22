package webserver

import (
	"context"
	"encoding/json"
	"errors"
	"testing"

	"github.com/mark3labs/mcp-go/mcp"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/uiautodev/uiautodev/webserver/device"
)

func newMCPLocationRequest(args map[string]any) mcp.CallToolRequest {
	return mcp.CallToolRequest{
		Params: mcp.CallToolParams{
			Arguments: args,
		},
	}
}

func withMCPLocationDevice(t *testing.T, dev device.Device) {
	t.Helper()
	device.RegisterRemoteDeviceResolver(func(deviceID string) (device.Device, bool) {
		return dev, deviceID == "x-test"
	})
	t.Cleanup(func() { device.RegisterRemoteDeviceResolver(nil) })
}

func mcpResultJSON(t *testing.T, result *mcp.CallToolResult) map[string]any {
	t.Helper()
	require.NotNil(t, result)
	require.Len(t, result.Content, 1)
	text, ok := result.Content[0].(mcp.TextContent)
	require.True(t, ok, "result content is %T", result.Content[0])
	var data map[string]any
	require.NoError(t, json.Unmarshal([]byte(text.Text), &data))
	return data
}

func TestMCPSetLocation(t *testing.T) {
	stub := &stubLocationDevice{}
	withMCPLocationDevice(t, stub)

	result, err := mcpSetLocationHandler(context.Background(), newMCPLocationRequest(map[string]any{
		"device_id": "x-test",
		"latitude":  31.2304,
		"longitude": 121.4737,
		"altitude":  10.0,
	}))
	require.NoError(t, err)
	require.Len(t, stub.locations, 1)
	assert.InDelta(t, 31.2304, stub.locations[0].Latitude, 1e-9)
	assert.InDelta(t, 121.4737, stub.locations[0].Longitude, 1e-9)
	require.NotNil(t, stub.locations[0].Altitude)
	assert.InDelta(t, 10.0, *stub.locations[0].Altitude, 1e-9)

	data := mcpResultJSON(t, result)
	assert.InDelta(t, 31.2304, data["latitude"], 1e-9)
	assert.InDelta(t, 121.4737, data["longitude"], 1e-9)
}

func TestMCPSetLocationRejectsInvalidArguments(t *testing.T) {
	stub := &stubLocationDevice{}
	withMCPLocationDevice(t, stub)

	tests := []struct {
		name string
		args map[string]any
	}{
		{name: "missing latitude", args: map[string]any{"device_id": "x-test", "longitude": 1.0}},
		{name: "missing longitude", args: map[string]any{"device_id": "x-test", "latitude": 1.0}},
		{name: "invalid latitude", args: map[string]any{"device_id": "x-test", "latitude": 90.1, "longitude": 1.0}},
		{name: "invalid longitude", args: map[string]any{"device_id": "x-test", "latitude": 1.0, "longitude": 180.1}},
		{name: "invalid altitude", args: map[string]any{"device_id": "x-test", "latitude": 1.0, "longitude": 2.0, "altitude": "high"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			_, err := mcpSetLocationHandler(context.Background(), newMCPLocationRequest(tt.args))
			require.Error(t, err)
		})
	}
	assert.Empty(t, stub.locations)
}

func TestMCPSetLocationUnsupportedDevice(t *testing.T) {
	withMCPLocationDevice(t, &stubTapDevice{})

	_, err := mcpSetLocationHandler(context.Background(), newMCPLocationRequest(map[string]any{
		"device_id": "x-test",
		"latitude":  1.0,
		"longitude": 2.0,
	}))
	require.ErrorIs(t, err, device.ErrLocationUnsupported)
}

func TestMCPClearLocation(t *testing.T) {
	stub := &stubLocationDevice{}
	withMCPLocationDevice(t, stub)

	result, err := mcpClearLocationHandler(context.Background(), newMCPLocationRequest(map[string]any{"device_id": "x-test"}))
	require.NoError(t, err)
	assert.Equal(t, 1, stub.clears)
	data := mcpResultJSON(t, result)
	assert.Equal(t, true, data["cleared"])
}

func TestMCPClearLocationUnsupportedDevice(t *testing.T) {
	stub := &stubLocationDevice{clearErr: device.ErrLocationClearUnsupported}
	withMCPLocationDevice(t, stub)

	_, err := mcpClearLocationHandler(context.Background(), newMCPLocationRequest(map[string]any{"device_id": "x-test"}))
	require.ErrorIs(t, err, device.ErrLocationClearUnsupported)
}

func TestMCPSetLocationAltitudeUnsupported(t *testing.T) {
	stub := &stubLocationDevice{setErr: device.ErrLocationAltitudeUnsupported}
	withMCPLocationDevice(t, stub)

	_, err := mcpSetLocationHandler(context.Background(), newMCPLocationRequest(map[string]any{
		"device_id": "x-test",
		"latitude":  1.0,
		"longitude": 2.0,
		"altitude":  10.0,
	}))
	require.ErrorIs(t, err, device.ErrLocationAltitudeUnsupported)
	assert.Contains(t, err.Error(), "altitude")
}

func TestMCPClearLocationRetryPassesThroughFailureThenSuccess(t *testing.T) {
	stub := &stubLocationDevice{clearErr: errors.New("device offline")}
	withMCPLocationDevice(t, stub)

	_, err := mcpClearLocationHandler(context.Background(), newMCPLocationRequest(map[string]any{"device_id": "x-test"}))
	require.Error(t, err)
	assert.Equal(t, 0, stub.clears)

	stub.clearErr = nil
	result, err := mcpClearLocationHandler(context.Background(), newMCPLocationRequest(map[string]any{"device_id": "x-test"}))
	require.NoError(t, err)
	assert.Equal(t, 1, stub.clears)
	assert.Equal(t, true, mcpResultJSON(t, result)["cleared"])
}
