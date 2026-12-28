package webserver

import (
	"context"
	"testing"
	"time"

	"github.com/mark3labs/mcp-go/mcp"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestMCPToolTimeoutPolicy(t *testing.T) {
	assert.Equal(t, defaultMCPToolTimeout, mcpToolTimeout("screenshot"))
	assert.Equal(t, defaultMCPToolTimeout, mcpToolTimeout("dump_xml"))
	assert.Equal(t, time.Duration(0), mcpToolTimeout("shell"))
}

func TestWithMCPToolTimeoutReturnsResult(t *testing.T) {
	handler := func(ctx context.Context, req mcp.CallToolRequest) (*mcp.CallToolResult, error) {
		return mcp.NewToolResultText("ok"), nil
	}
	got, err := withMCPToolTimeout("screenshot", time.Second, handler)(context.Background(), mcp.CallToolRequest{})
	require.NoError(t, err)
	require.Len(t, got.Content, 1)
	assert.Equal(t, "ok", got.Content[0].(mcp.TextContent).Text)
}

func TestWithMCPToolTimeoutExpires(t *testing.T) {
	handler := func(ctx context.Context, req mcp.CallToolRequest) (*mcp.CallToolResult, error) {
		time.Sleep(100 * time.Millisecond)
		return mcp.NewToolResultText("late"), nil
	}
	_, err := withMCPToolTimeout("screenshot", 10*time.Millisecond, handler)(context.Background(), mcp.CallToolRequest{})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "screenshot timed out after 10ms")
}

func TestWithMCPToolTimeoutZeroDisables(t *testing.T) {
	handler := func(ctx context.Context, req mcp.CallToolRequest) (*mcp.CallToolResult, error) {
		return mcp.NewToolResultText("ok"), nil
	}
	wrapped := withMCPToolTimeout("shell", 0, handler)
	got, err := wrapped(context.Background(), mcp.CallToolRequest{})
	require.NoError(t, err)
	require.Len(t, got.Content, 1)
}
