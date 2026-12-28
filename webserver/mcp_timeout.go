package webserver

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/mark3labs/mcp-go/mcp"
	"github.com/mark3labs/mcp-go/server"
)

// defaultMCPToolTimeout bounds MCP tool calls so a stuck device operation
// returns an error instead of hanging the request forever.
const defaultMCPToolTimeout = 30 * time.Second

// mcpToolTimeout returns the outer timeout for an MCP tool. Zero means the
// tool manages its own timeout.
func mcpToolTimeout(name string) time.Duration {
	if name == "shell" {
		return 0
	}
	return defaultMCPToolTimeout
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
