package webserver

import (
	"context"
	"net/http"
	"strings"

	"github.com/labstack/echo/v4"
)

// apiTokenAuthMiddleware resolves Authorization: Bearer and, on /mcp/* only,
// ?token= credentials against the configured API tokens. A match makes the
// request act as token:<id> with the token's display name and role, before the
// login middleware runs (which then skips its own checks).
//
// Query credentials are limited to MCP endpoints so device and API URLs never
// carry a token that could leak into proxy logs or browser history. A Bearer
// header always wins over the query parameter.
//
// An unknown Bearer value is passed through so JWT and management session
// tokens keep working. An unknown ?token= value on /mcp/* is rejected.
func apiTokenAuthMiddleware() echo.MiddlewareFunc {
	return func(next echo.HandlerFunc) echo.HandlerFunc {
		return func(c echo.Context) error {
			value := extractBearerToken(c)
			fromQuery := false
			if value == "" && strings.HasPrefix(c.Request().URL.Path, "/mcp/") {
				value = c.QueryParam("token")
				fromQuery = value != ""
			}
			if value == "" {
				return next(c)
			}

			token, ok, err := findAPIToken(value)
			if err != nil {
				return c.JSONPretty(http.StatusInternalServerError, APIResponse{
					Code:    500,
					Message: "failed to load API tokens",
				}, "  ")
			}
			var identity *requestIdentity
			if ok {
				identity = &requestIdentity{
					Identity: Identity{
						ID:        "token:" + token.ID,
						Name:      token.Name,
						TokenRole: token.Role,
					},
					SessionID: hashShort(token.Token),
					Source:    AuthSourceToken,
				}
			} else {
				user, userOK, userErr := findUserToken(value)
				if userErr != nil {
					return c.JSONPretty(http.StatusInternalServerError, APIResponse{
						Code:    500,
						Message: "failed to load user tokens",
					}, "  ")
				}
				if !userOK {
					if fromQuery {
						return c.JSONPretty(http.StatusUnauthorized, APIResponse{
							Code:    401,
							Message: "authentication required",
						}, "  ")
					}
					return next(c)
				}
				// A user token acts as the user's own identity so web and MCP
				// sessions share occupancy, roles and display names.
				identity = &requestIdentity{
					Identity: Identity{
						ID:        user.ID,
						Name:      user.Name,
						Email:     user.Email,
						AvatarURL: user.AvatarURL,
						TokenRole: user.Role,
					},
					SessionID: hashShort(user.Token),
					Source:    AuthSourceToken,
					UserToken: user.Token,
				}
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
