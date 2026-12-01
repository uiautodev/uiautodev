package webserver

import (
	"context"
	"net/http"
)

// mcpIdentityContextKey carries the resolved request identity to MCP tool
// handlers, which only receive a context.Context.
type mcpIdentityContextKey struct{}

// mcpIdentityFromContext returns the identity injected for the MCP request.
func mcpIdentityFromContext(ctx context.Context) *requestIdentity {
	identity, _ := ctx.Value(mcpIdentityContextKey{}).(*requestIdentity)
	return identity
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
