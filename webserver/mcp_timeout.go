package webserver

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"runtime/debug"
	"time"

	"github.com/mark3labs/mcp-go/mcp"
	"github.com/mark3labs/mcp-go/server"
)

const (
	// defaultMCPToolTimeout bounds ordinary MCP tool calls so a stuck device
	// operation returns an error instead of hanging the request forever.
	defaultMCPToolTimeout = 30 * time.Second
	// screenshotMCPToolTimeout leaves room for screencap's 10s timeout, the
	// yadb fallback (15s) plus file push/read and PNG encoding.
	screenshotMCPToolTimeout = 60 * time.Second
	// uiTreeMCPToolTimeout leaves room for the full UI tree fallback chain:
	// a11y, uiautomator (two 15s dumps), yadb (15s) and uiautomator2 (10s).
	uiTreeMCPToolTimeout = 90 * time.Second
	// appInstallMCPToolTimeout covers a URL download plus a device install, both
	// of which legitimately take minutes for game-sized bundles.
	appInstallMCPToolTimeout = 15 * time.Minute
	// appUninstallMCPToolTimeout covers the 1m iOS uninstall timeout and the
	// 2m cluster proxy timeout for proxied uninstalls, plus network overhead.
	appUninstallMCPToolTimeout = 3 * time.Minute
	// clipboardMCPToolTimeout covers Android's serialized clipboard pipeline:
	// yadb, the clipboard helper and content read/write commands each allow
	// the 30s core.ClipboardTimeoutMs.
	clipboardMCPToolTimeout = 3 * time.Minute
	// fillTextMCPToolTimeout covers ClearText and InputText as two consecutive
	// device operations that can each use a backend's 30s timeout.
	fillTextMCPToolTimeout = 90 * time.Second
	// batchMCPToolTimeout lets a batch of up to mcpBatchMaxCommands steps run,
	// each still bounded by its own per-tool timeout; the outer cap only stops
	// a batch that would hold the device indefinitely.
	batchMCPToolTimeout = 300 * time.Second
)

// mcpToolTimeout returns the outer timeout for an MCP tool. Zero means the
// tool manages its own timeout.
func mcpToolTimeout(name string) time.Duration {
	switch name {
	case "shell":
		return 0
	case "screenshot":
		return screenshotMCPToolTimeout
	case "dump_xml", "list_elements_on_screen", "find_elements_by_xpath":
		return uiTreeMCPToolTimeout
	case "app_install":
		return appInstallMCPToolTimeout
	case "app_uninstall":
		return appUninstallMCPToolTimeout
	case "clipboard":
		return clipboardMCPToolTimeout
	case "fill_text":
		return fillTextMCPToolTimeout
	case "batch_commands":
		return batchMCPToolTimeout
	default:
		return defaultMCPToolTimeout
	}
}

// withMCPToolTimeout wraps a tool handler with a deadline. A zero timeout
// leaves the handler untouched.
func withMCPToolTimeout(name string, timeout time.Duration, handler server.ToolHandlerFunc) server.ToolHandlerFunc {
	if timeout <= 0 {
		return handler
	}
	return func(ctx context.Context, req mcp.CallToolRequest) (*mcp.CallToolResult, error) {
		timeoutCtx, cancel := context.WithTimeout(ctx, timeout)
		defer cancel()

		type outcome struct {
			result *mcp.CallToolResult
			err    error
		}
		done := make(chan outcome, 1)
		go func() {
			defer func() {
				if r := recover(); r != nil {
					slog.Error("MCP tool handler panicked", "tool", name, "panic", r, "stack", string(debug.Stack()))
					done <- outcome{err: fmt.Errorf("%s panicked: %v", name, r)}
				}
			}()
			result, err := handler(timeoutCtx, req)
			done <- outcome{result: result, err: err}
		}()

		select {
		case out := <-done:
			return out.result, out.err
		case <-timeoutCtx.Done():
			if ctx.Err() != nil {
				if errors.Is(ctx.Err(), context.DeadlineExceeded) {
					return nil, context.DeadlineExceeded
				}
				return nil, ctx.Err()
			}
			return nil, fmt.Errorf("%s timed out after %s", name, timeout)
		}
	}
}
