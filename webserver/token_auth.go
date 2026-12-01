package webserver

import (
	"context"
	"net/http"

	"github.com/labstack/echo/v4"
)

// apiTokenAuthMiddleware resolves Authorization: Bearer and ?token= credentials
// against the configured API tokens. A match makes the request act as
// token:<id> with the token's display name and role, before the login middleware
// runs (which then skips its own checks).
//
// An unknown Bearer value is passed through so JWT and management session
// tokens keep working. An unknown ?token= value is rejected: that parameter is
// only ever an API token in this server.
func apiTokenAuthMiddleware() echo.MiddlewareFunc {
	return func(next echo.HandlerFunc) echo.HandlerFunc {
		return func(c echo.Context) error {
			value := c.QueryParam("token")
			fromQuery := value != ""
			if value == "" {
				value = extractBearerToken(c)
			}
			if value == "" {
				return next(c)
			}

			token, ok := findAPIToken(value)
			if !ok {
				if fromQuery {
					return c.JSONPretty(http.StatusUnauthorized, APIResponse{
						Code:    401,
						Message: "authentication required",
					}, "  ")
				}
				return next(c)
			}

			identity := &requestIdentity{
				Identity: Identity{
					ID:        "token:" + token.ID,
					Name:      token.Name,
					TokenRole: token.Role,
				},
				SessionID: hashShort(token.Token),
				Source:    AuthSourceToken,
			}
			c.Set(identityContextKey, identity)
			// MCP tool handlers only see the raw request context, so expose the
			// same identity there as well.
			ctx := context.WithValue(c.Request().Context(), mcpIdentityContextKey{}, identity)
			c.SetRequest(c.Request().WithContext(ctx))
			return next(c)
		}
	}
}
