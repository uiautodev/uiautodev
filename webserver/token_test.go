package webserver

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/labstack/echo/v4"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestCreateListDeleteAPIToken(t *testing.T) {
	isolateConfig(t)

	created, err := createAPIToken("Alice", TokenRoleAdmin)
	require.NoError(t, err)
	assert.True(t, strings.HasPrefix(created.Token, apiTokenPrefix))
	assert.NotEmpty(t, created.ID)
	assert.Equal(t, TokenRoleAdmin, created.Role)

	second, err := createAPIToken("Bob", TokenRoleUser)
	require.NoError(t, err)
	assert.NotEqual(t, created.Token, second.Token)

	tokens, err := getAPITokens()
	require.NoError(t, err)
	require.Len(t, tokens, 2)
	assert.Equal(t, "Alice", tokens[0].Name)
	assert.Equal(t, "Bob", tokens[1].Name)

	found, ok, err := findAPIToken(second.Token)
	require.NoError(t, err)
	require.True(t, ok)
	assert.Equal(t, second.ID, found.ID)
	_, ok, err = findAPIToken("ua-unknown")
	require.NoError(t, err)
	assert.False(t, ok)

	require.NoError(t, deleteAPIToken(created.ID))
	tokens, err = getAPITokens()
	require.NoError(t, err)
	require.Len(t, tokens, 1)
	assert.Equal(t, "Bob", tokens[0].Name)

	assert.ErrorIs(t, deleteAPIToken(created.ID), errTokenNotFound)
}

func TestCreateAPITokenValidation(t *testing.T) {
	isolateConfig(t)

	_, err := createAPIToken("Alice", TokenRoleAdmin)
	require.NoError(t, err)

	_, err = createAPIToken("alice", TokenRoleUser)
	assert.ErrorIs(t, err, errTokenNameExists)

	_, err = createAPIToken("   ", TokenRoleAdmin)
	assert.Error(t, err)

	_, err = createAPIToken("Carol", TokenRole("owner"))
	assert.Error(t, err)

	_, err = createAPIToken(strings.Repeat("x", maxAPITokenNameLen+1), TokenRoleUser)
	assert.Error(t, err)
}

// TestAPITokenCacheSeesExternalConfigChange keeps the README promise that token
// edits take effect immediately: writing config.json outside the API must
// invalidate the authentication cache.
func TestAPITokenCacheSeesExternalConfigChange(t *testing.T) {
	path := useTempConfig(t)
	_, err := createAPIToken("Alice", TokenRoleAdmin)
	require.NoError(t, err)

	tokens, err := getAPITokens()
	require.NoError(t, err)
	require.Len(t, tokens, 1)

	external := `{"api_tokens":[{"id":"external","name":"External","role":"admin","token":"ua-external-token"}]}`
	require.NoError(t, os.WriteFile(path, []byte(external), 0600))
	future := time.Now().Add(time.Minute)
	require.NoError(t, os.Chtimes(path, future, future))

	tokens, err = getAPITokens()
	require.NoError(t, err)
	require.Len(t, tokens, 1)
	assert.Equal(t, "External", tokens[0].Name)

	found, ok, err := findAPIToken("ua-external-token")
	require.NoError(t, err)
	require.True(t, ok)
	assert.Equal(t, "external", found.ID)
}

func TestLegacyMCPTokenMigration(t *testing.T) {
	path := useTempConfig(t)

	require.NoError(t, saveConfig(appConfig{MCPToken: "old-mcp-token"})) // pragma: allowlist secret

	tokens, err := getAPITokens()
	require.NoError(t, err)
	require.Len(t, tokens, 1)
	assert.Equal(t, legacyMCPTokenName, tokens[0].Name)
	assert.Equal(t, TokenRoleAdmin, tokens[0].Role)
	assert.Equal(t, "old-mcp-token", tokens[0].Token) // pragma: allowlist secret

	// The legacy field must not survive the startup migration on disk.
	require.NoError(t, migrateLegacyMCPToken())
	data, err := os.ReadFile(path)
	require.NoError(t, err)
	assert.NotContains(t, string(data), "mcp_token")
	assert.Contains(t, string(data), "api_tokens")
}

func TestLegacyMCPTokenMigrationNoopLeavesFileAlone(t *testing.T) {
	path := useTempConfig(t)
	require.NoError(t, saveConfig(appConfig{Password: "secret"}))
	before, err := os.ReadFile(path)
	require.NoError(t, err)

	require.NoError(t, migrateLegacyMCPToken())

	after, err := os.ReadFile(path)
	require.NoError(t, err)
	assert.Equal(t, string(before), string(after))
}

func TestLegacyMCPTokenMigrationKeepsUniqueName(t *testing.T) {
	isolateConfig(t)

	_, err := createAPIToken("MCP", TokenRoleUser)
	require.NoError(t, err)
	require.NoError(t, saveConfig(appConfig{APITokens: mustTokens(t), MCPToken: "old"}))

	tokens, err := getAPITokens()
	require.NoError(t, err)
	require.Len(t, tokens, 2)
	assert.Equal(t, "MCP", tokens[0].Name)
	assert.Equal(t, "MCP (legacy)", tokens[1].Name)
}

func mustTokens(t *testing.T) []APIToken {
	t.Helper()
	tokens, err := getAPITokens()
	require.NoError(t, err)
	return tokens
}

func TestTokenHandlers(t *testing.T) {
	isolateConfig(t)
	e := echo.New()
	e.GET("/api/v1/tokens", tokensListHandler)
	e.POST("/api/v1/tokens", tokensCreateHandler)
	e.PATCH("/api/v1/tokens/:token_id", tokensPatchHandler)
	e.PUT("/api/v1/tokens/:token_id/token", tokensResetHandler)
	e.DELETE("/api/v1/tokens/:token_id", tokensDeleteHandler)

	post := func(body string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(http.MethodPost, "/api/v1/tokens", strings.NewReader(body))
		req.Header.Set(echo.HeaderContentType, echo.MIMEApplicationJSON)
		rec := httptest.NewRecorder()
		e.ServeHTTP(rec, req)
		return rec
	}

	rec := post(`{"name":"Alice","role":"admin"}`)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	var createdResp struct {
		Data APIToken `json:"data"`
	}
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &createdResp))
	assert.Equal(t, TokenRoleAdmin, createdResp.Data.Role)
	assert.NotEmpty(t, createdResp.Data.Token)

	assert.Equal(t, http.StatusConflict, post(`{"name":"alice","role":"user"}`).Code)
	assert.Equal(t, http.StatusBadRequest, post(`{"name":"Bob","role":"owner"}`).Code)
	assert.Equal(t, http.StatusBadRequest, post(`{"name":"","role":"user"}`).Code)

	list := httptest.NewRecorder()
	e.ServeHTTP(list, httptest.NewRequest(http.MethodGet, "/api/v1/tokens", nil))
	require.Equal(t, http.StatusOK, list.Code)
	assert.Contains(t, list.Body.String(), "Alice")

	patchReq := httptest.NewRequest(http.MethodPatch, "/api/v1/tokens/"+createdResp.Data.ID,
		strings.NewReader(`{"role":"observer"}`))
	patchReq.Header.Set(echo.HeaderContentType, echo.MIMEApplicationJSON)
	patchRec := httptest.NewRecorder()
	e.ServeHTTP(patchRec, patchReq)
	require.Equal(t, http.StatusOK, patchRec.Code, patchRec.Body.String())
	var patchedResp struct {
		Data APIToken `json:"data"`
	}
	require.NoError(t, json.Unmarshal(patchRec.Body.Bytes(), &patchedResp))
	assert.Equal(t, TokenRoleObserver, patchedResp.Data.Role)

	resetRec := httptest.NewRecorder()
	e.ServeHTTP(resetRec, httptest.NewRequest(http.MethodPut, "/api/v1/tokens/"+createdResp.Data.ID+"/token", nil))
	require.Equal(t, http.StatusOK, resetRec.Code, resetRec.Body.String())

	deleteRec := httptest.NewRecorder()
	e.ServeHTTP(deleteRec, httptest.NewRequest(http.MethodDelete, "/api/v1/tokens/"+createdResp.Data.ID, nil))
	require.Equal(t, http.StatusOK, deleteRec.Code)

	deleteRec = httptest.NewRecorder()
	e.ServeHTTP(deleteRec, httptest.NewRequest(http.MethodDelete, "/api/v1/tokens/"+createdResp.Data.ID, nil))
	assert.Equal(t, http.StatusNotFound, deleteRec.Code)
}
