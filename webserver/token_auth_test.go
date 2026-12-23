package webserver

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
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
	whoamiHandler := func(c echo.Context) error {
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
	}
	e.GET("/whoami", whoamiHandler)
	e.GET("/mcp/whoami", whoamiHandler)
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

	t.Run("query token on MCP", func(t *testing.T) {
		body := whoami(t, e, httptest.NewRequest(http.MethodGet, "/mcp/whoami?token="+user.Token, nil))
		assert.Equal(t, "token:"+user.ID, body.ID)
		assert.Equal(t, "Bob", body.Name)
		assert.Equal(t, AuthSourceToken, body.Source)
		assert.Equal(t, TokenRoleUser, body.Role)
		assert.False(t, body.Anonymous)
		assert.Equal(t, body.ID, body.ContextID, "MCP handlers must see the same identity")
	})

	t.Run("query token ignored outside MCP", func(t *testing.T) {
		body := whoami(t, e, httptest.NewRequest(http.MethodGet, "/whoami?token="+user.Token, nil))
		assert.Equal(t, AuthSourceAnonymous, body.Source)
		assert.Empty(t, body.Role)
	})

	t.Run("bearer token", func(t *testing.T) {
		req := httptest.NewRequest(http.MethodGet, "/whoami", nil)
		req.Header.Set("Authorization", "Bearer "+admin.Token)
		body := whoami(t, e, req)
		assert.Equal(t, "token:"+admin.ID, body.ID)
		assert.Equal(t, TokenRoleAdmin, body.Role)
	})

	t.Run("bearer wins over query", func(t *testing.T) {
		req := httptest.NewRequest(http.MethodGet, "/mcp/whoami?token="+user.Token, nil)
		req.Header.Set("Authorization", "Bearer "+admin.Token)
		body := whoami(t, e, req)
		assert.Equal(t, "token:"+admin.ID, body.ID)
		assert.Equal(t, TokenRoleAdmin, body.Role)
	})

	t.Run("session is stable per token", func(t *testing.T) {
		first := whoami(t, e, httptest.NewRequest(http.MethodGet, "/mcp/whoami?token="+admin.Token, nil))
		second := whoami(t, e, httptest.NewRequest(http.MethodGet, "/mcp/whoami?token="+admin.Token, nil))
		assert.Equal(t, first.Session, second.Session)
		assert.Equal(t, hashShort(admin.Token), first.Session)
	})

	t.Run("unknown MCP query token is rejected", func(t *testing.T) {
		rec := httptest.NewRecorder()
		e.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/mcp/whoami?token=nope", nil))
		assert.Equal(t, http.StatusUnauthorized, rec.Code)
	})

	t.Run("unknown query outside MCP falls through", func(t *testing.T) {
		body := whoami(t, e, httptest.NewRequest(http.MethodGet, "/whoami?token=nope", nil))
		assert.Equal(t, AuthSourceAnonymous, body.Source)
	})

	t.Run("unknown bearer falls through to anonymous", func(t *testing.T) {
		req := httptest.NewRequest(http.MethodGet, "/whoami", nil)
		req.Header.Set("Authorization", "Bearer not-an-api-token")
		body := whoami(t, e, req)
		assert.Equal(t, AuthSourceAnonymous, body.Source)
		assert.Empty(t, body.Role)
	})
}

func TestAPITokenThroughRealServerMiddleware(t *testing.T) {
	useTempConfig(t)
	useSyntheticDevices(t)
	admin, err := createAPIToken("admin-e2e", TokenRoleAdmin)
	require.NoError(t, err)
	user, err := createAPIToken("user-e2e", TokenRoleUser)
	require.NoError(t, err)

	cfg := defaultAccessConfig()
	cfg.Presence.Takeover = TakeoverNone
	_, err = setAccessConfig(cfg)
	require.NoError(t, err)

	e := CreateEchoServerWithConfig(ServerConfig{
		AuthUsers:         []string{"alice:secret"},
		DisablePluginAuth: true,
	})

	request := func(method, path, token string, body string) *httptest.ResponseRecorder {
		var req *http.Request
		if body == "" {
			req = httptest.NewRequest(method, path, nil)
		} else {
			req = httptest.NewRequest(method, path, strings.NewReader(body))
			req.Header.Set(echo.HeaderContentType, echo.MIMEApplicationJSON)
		}
		if token != "" {
			req.Header.Set("Authorization", "Bearer "+token)
		}
		rec := httptest.NewRecorder()
		e.ServeHTTP(rec, req)
		return rec
	}

	// setupMiddleware must resolve the token before the login middleware: with
	// -auth enabled the same request without a token is rejected. /api/v1/me is
	// hardware-independent, so this also runs on CI runners without adb.
	assert.Equal(t, http.StatusUnauthorized, request(http.MethodGet, "/api/v1/me", "", "").Code)
	me := request(http.MethodGet, "/api/v1/me", admin.Token, "")
	require.Equal(t, http.StatusOK, me.Code, me.Body.String())
	assert.Contains(t, me.Body.String(), `"auth_source": "token"`)

	// Tool metadata remains public even with login auth enabled.
	assert.Equal(t, http.StatusOK, request(http.MethodGet, "/mcp/tools", "", "").Code)

	const deviceID = "a-token-e2e"
	t.Cleanup(func() { presenceManagerInstance.ReleaseDevice(deviceID) })

	alice := testIdentity("anon:alice", "sess-alice")
	if _, perr := presenceManagerInstance.Acquire(deviceID, alice, AccessModeControl, false, "ip", "ua"); perr != nil {
		t.Fatalf("alice acquire failed: %+v", perr)
	}

	body := `{"mode":"control"}`
	path := "/api/v1/devices/" + deviceID + "/presence"
	busy := request(http.MethodPut, path, user.Token, body)
	require.Equal(t, http.StatusLocked, busy.Code, busy.Body.String())

	// Under the none takeover policy neither a user token nor an admin token may
	// take the device over.
	taken := request(http.MethodPut, path, admin.Token, body)
	require.Equal(t, http.StatusLocked, taken.Code, taken.Body.String())

	// With the admin takeover policy the admin token can take over, while the user
	// token still cannot.
	cfg.Presence.Takeover = TakeoverAdmin
	_, err = setAccessConfig(cfg)
	require.NoError(t, err)

	stillBusy := request(http.MethodPut, path, user.Token, body)
	require.Equal(t, http.StatusLocked, stillBusy.Code, stillBusy.Body.String())

	taken = request(http.MethodPut, path, admin.Token, `{"mode":"control","takeover":true}`)
	require.Equal(t, http.StatusOK, taken.Code, taken.Body.String())
	var occ Occupancy
	require.NoError(t, json.Unmarshal(taken.Body.Bytes(), &struct {
		Data *Occupancy `json:"data"`
	}{Data: &occ}))
	assert.Equal(t, OccupancyMine, occ.State)
	require.NotEmpty(t, occ.SessionID)
	assert.Equal(t, AccessModeControl, occ.Mode)
}

func TestMCPIdentityMiddlewareCarriesEveryIdentitySource(t *testing.T) {
	useTempConfig(t)
	cfg := defaultAccessConfig()
	cfg.Auth.TrustedProxies = []string{"127.0.0.1/32", "::1/128"}
	_, err := setAccessConfig(cfg)
	require.NoError(t, err)

	e := echo.New()
	// Stand-in for the login middleware, which only sets "username".
	e.Use(func(next echo.HandlerFunc) echo.HandlerFunc {
		return func(c echo.Context) error {
			if user := c.Request().Header.Get("X-Test-User"); user != "" {
				c.Set("username", user)
			}
			return next(c)
		}
	})
	e.Use(identityMiddleware())
	e.Use(mcpIdentityMiddleware())
	e.GET("/mcp/whoami", func(c echo.Context) error {
		identity, ok := identityFrom(c)
		if !ok {
			return c.NoContent(http.StatusInternalServerError)
		}
		contextIdentity := mcpIdentityFromContext(c.Request().Context())
		if contextIdentity == nil {
			return c.JSON(http.StatusInternalServerError, map[string]string{"error": "missing MCP identity"})
		}
		return c.JSON(http.StatusOK, map[string]string{
			"identity": identity.ID,
			"context":  contextIdentity.ID,
			"source":   string(identity.Source),
		})
	})

	request := func(req *http.Request) map[string]string {
		t.Helper()
		rec := httptest.NewRecorder()
		e.ServeHTTP(rec, req)
		require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
		var body map[string]string
		require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &body))
		assert.Equal(t, body["identity"], body["context"], "MCP handlers must see the resolved identity")
		return body
	}

	anonymous := request(httptest.NewRequest(http.MethodGet, "/mcp/whoami", nil))
	assert.Equal(t, string(AuthSourceAnonymous), anonymous["source"])

	login := httptest.NewRequest(http.MethodGet, "/mcp/whoami", nil)
	login.Header.Set("X-Test-User", "alice")
	assert.Equal(t, "login:alice", request(login)["identity"])

	proxy := httptest.NewRequest(http.MethodGet, "/mcp/whoami", nil)
	proxy.RemoteAddr = "127.0.0.1:1234"
	proxy.Header.Set("X-Forwarded-User", "bob")
	assert.Equal(t, "proxy:bob", request(proxy)["identity"])
}

func TestMCPTokenGateRequiresAuthWhenTokensConfigured(t *testing.T) {
	useTempConfig(t)
	e := echo.New()
	e.Use(apiTokenAuthMiddleware())
	// Stand-in for the login middleware.
	e.Use(func(next echo.HandlerFunc) echo.HandlerFunc {
		return func(c echo.Context) error {
			if user := c.Request().Header.Get("X-Test-User"); user != "" {
				c.Set("username", user)
			}
			return next(c)
		}
	})
	e.Use(identityMiddleware())
	e.Use(mcpIdentityMiddleware())
	e.Use(mcpTokenGateMiddleware())
	e.Any("/mcp/http", func(c echo.Context) error { return c.NoContent(http.StatusOK) })
	e.GET("/mcp/tools", func(c echo.Context) error { return c.NoContent(http.StatusOK) })

	do := func(req *http.Request) int {
		rec := httptest.NewRecorder()
		e.ServeHTTP(rec, req)
		return rec.Code
	}

	// No tokens configured: an open deployment stays open.
	assert.Equal(t, http.StatusOK, do(httptest.NewRequest(http.MethodPost, "/mcp/http", nil)))

	token, err := createAPIToken("gate", TokenRoleAdmin)
	require.NoError(t, err)

	// Once tokens exist, anonymous MCP is rejected even without -auth, while
	// tool metadata stays public.
	assert.Equal(t, http.StatusUnauthorized, do(httptest.NewRequest(http.MethodPost, "/mcp/http", nil)))
	assert.Equal(t, http.StatusOK, do(httptest.NewRequest(http.MethodGet, "/mcp/tools", nil)))

	withToken := httptest.NewRequest(http.MethodPost, "/mcp/http", nil)
	withToken.Header.Set("Authorization", "Bearer "+token.Token)
	assert.Equal(t, http.StatusOK, do(withToken))

	login := httptest.NewRequest(http.MethodPost, "/mcp/http", nil)
	login.Header.Set("X-Test-User", "alice")
	assert.Equal(t, http.StatusOK, do(login), "a logged-in user must not need an API token")
}

func TestAPITokenAuthConfigError(t *testing.T) {
	path := useTempConfig(t)
	require.NoError(t, os.WriteFile(path, []byte("{not-json"), 0600))

	e := echo.New()
	e.Use(apiTokenAuthMiddleware())
	e.GET("/whoami", func(c echo.Context) error { return c.NoContent(http.StatusOK) })

	req := httptest.NewRequest(http.MethodGet, "/whoami", nil)
	req.Header.Set("Authorization", "Bearer any-token")
	rec := httptest.NewRecorder()
	e.ServeHTTP(rec, req)
	assert.Equal(t, http.StatusInternalServerError, rec.Code)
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
