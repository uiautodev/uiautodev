package webserver

import (
	"context"
	"net/http"
	"strings"

	"github.com/labstack/echo/v4"
)

// mcpIdentityContextKey carries the resolved request identity to MCP tool
// handlers, which only receive a context.Context.
type mcpIdentityContextKey struct{}

// mcpIdentityFromContext returns the identity injected for the MCP request.
func mcpIdentityFromContext(ctx context.Context) *requestIdentity {
	identity, _ := ctx.Value(mcpIdentityContextKey{}).(*requestIdentity)
	return identity
}

// mcpIdentityMiddleware mirrors the identity resolved by identityMiddleware into
// the request context MCP tool handlers receive. The API token middleware does
// this while authenticating a token, but login, trusted-proxy and anonymous
// callers need it too: without it mcpEnsureDeviceSession treats them as free
// and skips every occupancy and read-only check.
func mcpIdentityMiddleware() echo.MiddlewareFunc {
	return func(next echo.HandlerFunc) echo.HandlerFunc {
		return func(c echo.Context) error {
			if strings.HasPrefix(c.Request().URL.Path, "/mcp/") {
				if identity, ok := identityFrom(c); ok {
					ctx := context.WithValue(c.Request().Context(), mcpIdentityContextKey{}, identity)
					c.SetRequest(c.Request().WithContext(ctx))
				}
			}
			return next(c)
		}
	}
}

// mcpTokenGateMiddleware keeps anonymous callers out of the HTTP/SSE MCP
// transports: those callers have no stable name, so occupancy, audit trails and
// token rules cannot be applied to them. A token, a login session or a trusted
// proxy identity keeps working; the standalone stdio server bypasses HTTP
// entirely and stays available to anonymous local users. Tool metadata stays
// public so the MCP page can list tools before the visitor logs in.
func mcpTokenGateMiddleware() echo.MiddlewareFunc {
	return func(next echo.HandlerFunc) echo.HandlerFunc {
		return func(c echo.Context) error {
			path := c.Request().URL.Path
			if !strings.HasPrefix(path, "/mcp/") || path == "/mcp/tools" {
				return next(c)
			}
			identity, ok := identityFrom(c)
			if ok && !identity.Anonymous {
				return next(c)
			}
			return c.JSONPretty(http.StatusUnauthorized, APIResponse{
				Code:    401,
				Message: "authentication required",
			}, "  ")
		}
	}
}

// mcpContextWithIdentity copies the identity and the device access filter from
// the HTTP request context into the context handed to MCP tool handlers. It is
// used as the SSE/streamable HTTP context function.
func mcpContextWithIdentity(ctx context.Context, r *http.Request) context.Context {
	if filter := deviceFilterFromContext(r.Context()); filter != nil {
		ctx = context.WithValue(ctx, deviceAccessFilterContextKey{}, filter)
	}
	identity, ok := r.Context().Value(mcpIdentityContextKey{}).(*requestIdentity)
	if !ok || identity == nil {
		return ctx
	}
	return context.WithValue(ctx, mcpIdentityContextKey{}, identity)
}
