package webserver

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/labstack/echo/v4"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

type whoamiResponse struct {
	ID        string     `json:"id"`
	Name      string     `json:"name"`
	Source    AuthSource `json:"source"`
	Role      TokenRole  `json:"role"`
	Session   string     `json:"session"`
	Anonymous bool       `json:"anonymous"`
	ContextID string     `json:"context_id"`
}

func newTokenTestServer() *echo.Echo {
	e := echo.New()
	e.Use(apiTokenAuthMiddleware())
	e.Use(identityMiddleware())
	e.GET("/whoami", func(c echo.Context) error {
		identity, ok := identityFrom(c)
		if !ok {
			return c.JSON(http.StatusInternalServerError, map[string]any{"error": "missing identity"})
		}
		contextIdentity := mcpIdentityFromContext(c.Request().Context())
		contextID := ""
		if contextIdentity != nil {
			contextID = contextIdentity.ID
		}
		return c.JSON(http.StatusOK, whoamiResponse{
			ID:        identity.ID,
			Name:      identity.Name,
			Source:    identity.Source,
			Role:      identity.TokenRole,
			Session:   identity.SessionID,
			Anonymous: identity.Anonymous,
			ContextID: contextID,
		})
	})
	return e
}

func whoami(t *testing.T, e *echo.Echo, req *http.Request) whoamiResponse {
	t.Helper()
	rec := httptest.NewRecorder()
	e.ServeHTTP(rec, req)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	var body whoamiResponse
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &body))
	return body
}

func TestAPITokenAuthMiddleware(t *testing.T) {
	isolateConfig(t)
	admin, err := createAPIToken("Alice", TokenRoleAdmin)
	require.NoError(t, err)
	user, err := createAPIToken("Bob", TokenRoleUser)
	require.NoError(t, err)
	e := newTokenTestServer()

	t.Run("query token", func(t *testing.T) {
		body := whoami(t, e, httptest.NewRequest(http.MethodGet, "/whoami?token="+user.Token, nil))
		assert.Equal(t, "token:"+user.ID, body.ID)
		assert.Equal(t, "Bob", body.Name)
		assert.Equal(t, AuthSourceToken, body.Source)
		assert.Equal(t, TokenRoleUser, body.Role)
		assert.False(t, body.Anonymous)
		assert.Equal(t, body.ID, body.ContextID, "MCP handlers must see the same identity")
	})

	t.Run("bearer token", func(t *testing.T) {
		req := httptest.NewRequest(http.MethodGet, "/whoami", nil)
		req.Header.Set("Authorization", "Bearer "+admin.Token)
		body := whoami(t, e, req)
		assert.Equal(t, "token:"+admin.ID, body.ID)
		assert.Equal(t, TokenRoleAdmin, body.Role)
	})

	t.Run("session is stable per token", func(t *testing.T) {
		first := whoami(t, e, httptest.NewRequest(http.MethodGet, "/whoami?token="+admin.Token, nil))
		second := whoami(t, e, httptest.NewRequest(http.MethodGet, "/whoami?token="+admin.Token, nil))
		assert.Equal(t, first.Session, second.Session)
		assert.Equal(t, hashShort(admin.Token), first.Session)
	})

	t.Run("unknown query token is rejected", func(t *testing.T) {
		rec := httptest.NewRecorder()
		e.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/whoami?token=nope", nil))
		assert.Equal(t, http.StatusUnauthorized, rec.Code)
	})

	t.Run("unknown bearer falls through to anonymous", func(t *testing.T) {
		req := httptest.NewRequest(http.MethodGet, "/whoami", nil)
		req.Header.Set("Authorization", "Bearer not-an-api-token")
		body := whoami(t, e, req)
		assert.Equal(t, AuthSourceAnonymous, body.Source)
		assert.Empty(t, body.Role)
	})
}

func TestAPITokenBypassesLoginAuth(t *testing.T) {
	isolateConfig(t)
	token, err := createAPIToken("MCP client", TokenRoleAdmin)
	require.NoError(t, err)
	secret := []byte("test-secret-0123456789")
	e := echo.New()
	e.Use(apiTokenAuthMiddleware())
	e.Use(JWTAuthMiddleware([]string{"alice:secret"}, secret))
	e.GET("/mcp/sse", func(c echo.Context) error {
		return c.String(http.StatusOK, "ok")
	})

	do := func(req *http.Request) int {
		rec := httptest.NewRecorder()
		e.ServeHTTP(rec, req)
		return rec.Code
	}

	assert.Equal(t, http.StatusUnauthorized, do(httptest.NewRequest(http.MethodGet, "/mcp/sse", nil)))
	assert.Equal(t, http.StatusOK, do(httptest.NewRequest(http.MethodGet, "/mcp/sse?token="+token.Token, nil)))

	req := httptest.NewRequest(http.MethodGet, "/mcp/sse", nil)
	req.Header.Set("Authorization", "Bearer "+token.Token)
	assert.Equal(t, http.StatusOK, do(req))

	basic := httptest.NewRequest(http.MethodGet, "/mcp/sse", nil)
	basic.SetBasicAuth("alice", "secret")
	assert.Equal(t, http.StatusOK, do(basic), "login auth must keep working without a token")

	assert.Equal(t, http.StatusUnauthorized, do(httptest.NewRequest(http.MethodGet, "/mcp/sse?token=nope", nil)))
}
