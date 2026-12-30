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
	assert.Equal(t, defaultMCPToolTimeout, mcpToolTimeout("tap"))
	assert.Equal(t, screenshotMCPToolTimeout, mcpToolTimeout("screenshot"))
	assert.Equal(t, uiTreeMCPToolTimeout, mcpToolTimeout("dump_xml"))
	assert.Equal(t, uiTreeMCPToolTimeout, mcpToolTimeout("list_elements_on_screen"))
	assert.Equal(t, uiTreeMCPToolTimeout, mcpToolTimeout("find_elements_by_xpath"))
	assert.Equal(t, batchMCPToolTimeout, mcpToolTimeout("batch_commands"))
	assert.Equal(t, appInstallMCPToolTimeout, mcpToolTimeout("app_install"))
	assert.Equal(t, appUninstallMCPToolTimeout, mcpToolTimeout("app_uninstall"))
	assert.Equal(t, clipboardMCPToolTimeout, mcpToolTimeout("clipboard"))
	assert.Equal(t, fillTextMCPToolTimeout, mcpToolTimeout("fill_text"))
	assert.Equal(t, time.Duration(0), mcpToolTimeout("shell"))
}

func TestMCPToolTimeoutBudgetsCoverFallbackChains(t *testing.T) {
	// screenshot: 10s screencap + 15s yadb + push/read/remove/encode headroom.
	assert.Greater(t, screenshotMCPToolTimeout, 30*time.Second)
	// UI tree: a11y + two 15s uiautomator dumps + 15s yadb + 10s u2.
	assert.Greater(t, uiTreeMCPToolTimeout, 65*time.Second)
	// app_uninstall: cluster proxy allows 2m for a proxied uninstall.
	assert.Greater(t, appUninstallMCPToolTimeout, 2*time.Minute)
	// clipboard: Android read runs yadb, helper and content read serially at
	// 30s each; image writes run several more 30s content commands.
	assert.Greater(t, clipboardMCPToolTimeout, 2*time.Minute)
	// fill_text: ClearText and InputText can each use a 30s backend timeout.
	assert.Greater(t, fillTextMCPToolTimeout, 60*time.Second)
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

func TestWithMCPToolTimeoutCancelsHandlerContext(t *testing.T) {
	canceled := make(chan struct{})
	handler := func(ctx context.Context, req mcp.CallToolRequest) (*mcp.CallToolResult, error) {
		<-ctx.Done()
		close(canceled)
		return nil, ctx.Err()
	}
	_, err := withMCPToolTimeout("screenshot", 20*time.Millisecond, handler)(context.Background(), mcp.CallToolRequest{})
	require.Error(t, err)
	select {
	case <-canceled:
	case <-time.After(time.Second):
		t.Fatal("handler context was not canceled on timeout")
	}
}

func TestWithMCPToolTimeoutRecoversPanic(t *testing.T) {
	handler := func(ctx context.Context, req mcp.CallToolRequest) (*mcp.CallToolResult, error) {
		panic("boom")
	}
	_, err := withMCPToolTimeout("screenshot", time.Second, handler)(context.Background(), mcp.CallToolRequest{})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "screenshot panicked")
	assert.Contains(t, err.Error(), "boom")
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
