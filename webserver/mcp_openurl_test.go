package webserver

import (
	"context"
	"errors"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/uiautodev/uiautodev/webserver/device"
)

func TestMCPOpenURL(t *testing.T) {
	stub := &stubOpenURLDevice{}
	withMCPLocationDevice(t, stub)

	result, err := mcpOpenURLHandler(context.Background(), newMCPLocationRequest(map[string]any{
		"device_id": "x-test",
		"url":       "  https://example.com/a?x=1&y=2  ",
	}))
	require.NoError(t, err)
	assert.Equal(t, []string{"https://example.com/a?x=1&y=2"}, stub.opens)
	data := mcpResultJSON(t, result)
	assert.Equal(t, "https://example.com/a?x=1&y=2", data["url"])
}

func TestMCPOpenURLRejectsInvalidArguments(t *testing.T) {
	stub := &stubOpenURLDevice{}
	withMCPLocationDevice(t, stub)

	tests := []struct {
		name string
		args map[string]any
	}{
		{name: "missing device", args: map[string]any{"url": "https://example.com"}},
		{name: "missing url", args: map[string]any{"device_id": "x-test"}},
		{name: "non-string url", args: map[string]any{"device_id": "x-test", "url": 123}},
		{name: "empty url", args: map[string]any{"device_id": "x-test", "url": ""}},
		{name: "invalid scheme", args: map[string]any{"device_id": "x-test", "url": "ftp://example.com"}},
		{name: "missing host", args: map[string]any{"device_id": "x-test", "url": "https:///path"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			_, err := mcpOpenURLHandler(context.Background(), newMCPLocationRequest(tt.args))
			require.Error(t, err)
		})
	}
	assert.Empty(t, stub.opens)
}

func TestMCPOpenURLUnsupportedDevice(t *testing.T) {
	withMCPLocationDevice(t, &stubTapDevice{})

	_, err := mcpOpenURLHandler(context.Background(), newMCPLocationRequest(map[string]any{
		"device_id": "x-test",
		"url":       "https://example.com",
	}))
	require.ErrorIs(t, err, device.ErrOpenURLUnsupported)
}

func TestMCPOpenURLPropagatesFailure(t *testing.T) {
	stub := &stubOpenURLDevice{openErr: errors.New("device offline")}
	withMCPLocationDevice(t, stub)

	_, err := mcpOpenURLHandler(context.Background(), newMCPLocationRequest(map[string]any{
		"device_id": "x-test",
		"url":       "https://example.com",
	}))
	require.Error(t, err)
	assert.Contains(t, err.Error(), "device offline")
}
