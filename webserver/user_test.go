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

func TestEnsureUserTokenPersistsExtensibleUserJSON(t *testing.T) {
	useTempConfig(t)

	record, err := ensureUserToken(Identity{ID: "login:alice", Name: "Alice", Email: "alice@example.com"})
	require.NoError(t, err)
	assert.Equal(t, "login:alice", record.ID)
	assert.Equal(t, TokenRoleUser, record.Role)
	assert.True(t, strings.HasPrefix(record.Token, apiTokenPrefix))
	assert.NotNil(t, record.CreatedAt)

	// Repeated calls return the same token and update profile fields in place.
	again, err := ensureUserToken(Identity{ID: "login:alice", Name: "Alice Smith", Email: "alice@example.com"})
	require.NoError(t, err)
	assert.Equal(t, record.Token, again.Token)
	assert.Equal(t, "Alice Smith", again.Name)

	raw, err := os.ReadFile(userStorePath())
	require.NoError(t, err)
	var decoded map[string]any
	require.NoError(t, json.Unmarshal(raw, &decoded))
	assert.EqualValues(t, userFileVersion, decoded["version"])
	users, ok := decoded["users"].(map[string]any)
	require.True(t, ok, "user.json must key records under users: %s", raw)
	entry, ok := users["login:alice"].(map[string]any)
	require.True(t, ok)
	assert.Equal(t, record.Token, entry["token"])

	// Anonymous callers never get a user token.
	anonymous, err := ensureUserToken(Identity{Name: "Anonymous", Anonymous: true})
	require.NoError(t, err)
	assert.Empty(t, anonymous.Token)

	usersList, err := listUsers("")
	require.NoError(t, err)
	require.Len(t, usersList, 1)
}

func TestUserTokenAuthenticatesAndMeExposesIt(t *testing.T) {
	useTempConfig(t)

	// A trusted-proxy login creates the user token during identity resolution.
	e := newIdentityProbe(t)
	e.GET("/api/v1/me", meHandler)
	req := httptest.NewRequest(http.MethodGet, "/api/v1/me", nil)
	req.RemoteAddr = "127.0.0.1:5555"
	req.Header.Set("X-Forwarded-User", "alice")
	req.Header.Set("X-Forwarded-Preferred-Username", "Alice")
	rec := httptest.NewRecorder()
	e.ServeHTTP(rec, req)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	var meResp struct {
		Data MeResponse `json:"data"`
	}
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &meResp))
	require.NotEmpty(t, meResp.Data.Token)
	assert.Equal(t, TokenRoleUser, meResp.Data.Role)

	// The generated user token authenticates a request as the same identity.
	server := newTokenTestServer()
	authReq := httptest.NewRequest(http.MethodGet, "/mcp/whoami?token="+meResp.Data.Token, nil)
	body := whoami(t, server, authReq)
	assert.Equal(t, "proxy:alice", body.ID)
	assert.Equal(t, "Alice", body.Name)
	assert.Equal(t, TokenRoleUser, body.Role)
	assert.Equal(t, AuthSourceToken, body.Source)
	assert.False(t, body.Anonymous)
	assert.Equal(t, "proxy:alice", body.ContextID)
}

func TestUserManagementHandlersAndStore(t *testing.T) {
	useTempConfig(t)

	alice, err := ensureUserToken(Identity{ID: "login:alice", Name: "Alice", Email: "alice@example.com"})
	require.NoError(t, err)
	bob, err := ensureUserToken(Identity{ID: "proxy:bob", Name: "Bob", Email: "bob@example.com"})
	require.NoError(t, err)
	_, err = ensureUserToken(Identity{ID: "login:carol", Name: "Carol"})
	require.NoError(t, err)

	// Substring filtering matches id, name and email case-insensitively.
	filtered, err := listUsers("BOB@EXAMPLE")
	require.NoError(t, err)
	require.Len(t, filtered, 1)
	assert.Equal(t, bob.ID, filtered[0].ID)

	updated, err := updateUserRole(alice.ID, TokenRoleObserver)
	require.NoError(t, err)
	assert.Equal(t, TokenRoleObserver, updated.Role)
	_, err = updateUserRole(alice.ID, TokenRole("owner"))
	require.Error(t, err)
	_, err = updateUserRole("login:missing", TokenRoleUser)
	assert.ErrorIs(t, err, errUserNotFound)

	rotated, err := resetUserToken(alice.ID)
	require.NoError(t, err)
	assert.NotEqual(t, alice.Token, rotated.Token)
	_, ok, err := findUserToken(alice.Token)
	require.NoError(t, err)
	assert.False(t, ok, "old user token must stop working after reset")
	found, ok, err := findUserToken(rotated.Token)
	require.NoError(t, err)
	require.True(t, ok)
	assert.Equal(t, TokenRoleObserver, found.Role)

	// Handler routes.
	e := echo.New()
	e.GET("/api/v1/users", usersListHandler)
	e.PATCH("/api/v1/users/:id", usersPatchHandler)
	e.PUT("/api/v1/users/:id/token", usersResetTokenHandler)

	list := httptest.NewRecorder()
	e.ServeHTTP(list, httptest.NewRequest(http.MethodGet, "/api/v1/users?q=alice", nil))
	require.Equal(t, http.StatusOK, list.Code, list.Body.String())
	assert.Contains(t, list.Body.String(), alice.ID)
	assert.NotContains(t, list.Body.String(), bob.ID)

	patch := httptest.NewRequest(http.MethodPatch, "/api/v1/users/"+strings.ReplaceAll(alice.ID, ":", "%3A"), strings.NewReader(`{"role":"user"}`))
	patch.Header.Set(echo.HeaderContentType, echo.MIMEApplicationJSON)
	patchRec := httptest.NewRecorder()
	e.ServeHTTP(patchRec, patch)
	require.Equal(t, http.StatusOK, patchRec.Code, patchRec.Body.String())
	assert.Contains(t, patchRec.Body.String(), `"role": "user"`)

	resetRec := httptest.NewRecorder()
	e.ServeHTTP(resetRec, httptest.NewRequest(http.MethodPut, "/api/v1/users/"+strings.ReplaceAll(alice.ID, ":", "%3A")+"/token", nil))
	require.Equal(t, http.StatusOK, resetRec.Code, resetRec.Body.String())

	missing := httptest.NewRecorder()
	e.ServeHTTP(missing, httptest.NewRequest(http.MethodPut, "/api/v1/users/login:missing/token", nil))
	assert.Equal(t, http.StatusNotFound, missing.Code)
}

func TestObserverRoleCannotControlDevice(t *testing.T) {
	manager := newTestPresenceManager(t)
	observer := requestIdentity{
		Identity:  Identity{ID: "token:observer", Name: "Observer", TokenRole: TokenRoleObserver},
		SessionID: "sess-observer",
		Source:    AuthSourceToken,
	}

	occ, perr := manager.Acquire("a-1", observer, AccessModeControl, false, "ip", "ua")
	require.NotNil(t, perr)
	assert.Equal(t, http.StatusForbidden, perr.Status)
	assert.Equal(t, "readonly", perr.Code)
	assert.False(t, occ.Mine)

	occ, perr = manager.AcquireAuto("a-1", observer, "ip", "ua")
	require.Nil(t, perr)
	assert.Equal(t, OccupancyReadOnly, occ.State)

	// Even when someone else controls the device, an observer is never offered
	// takeover, even under the permissive takeover policy.
	cfg := defaultAccessConfig()
	cfg.Presence.Takeover = TakeoverAll
	_, err := setAccessConfig(cfg)
	require.NoError(t, err)
	alice := testIdentity("anon:alice", "sess-alice")
	_, perr = manager.Acquire("a-2", alice, AccessModeControl, false, "ip", "ua")
	require.Nil(t, perr)
	occ, perr = manager.Acquire("a-2", observer, AccessModeControl, true, "ip", "ua")
	require.NotNil(t, perr)
	assert.Equal(t, "readonly", perr.Code)
	assert.False(t, occ.CanTakeover)
}

func TestObserverDeniedControlEvenWhenPresenceDisabled(t *testing.T) {
	useTempConfig(t)
	cfg := defaultAccessConfig()
	cfg.Presence.Enabled = false
	_, err := setAccessConfig(cfg)
	require.NoError(t, err)

	manager := NewPresenceManager(nil)
	t.Cleanup(manager.Close)

	newServer := func(role TokenRole) *echo.Echo {
		e := echo.New()
		e.Use(func(next echo.HandlerFunc) echo.HandlerFunc {
			return func(c echo.Context) error {
				identity := &requestIdentity{
					Identity:  Identity{ID: "login:alice", Name: "Alice", TokenRole: role},
					SessionID: "sess",
					Source:    AuthSourceLogin,
				}
				c.Set(identityContextKey, identity)
				return next(c)
			}
		})
		e.Use(presenceMiddleware(manager))
		e.POST("/api/v1/devices/:device_id/actions/tap", func(c echo.Context) error {
			return c.String(http.StatusOK, "ok")
		})
		e.GET("/stream/devices/:device_id/*", func(c echo.Context) error {
			if StreamReadOnly(c.Request().Context()) {
				return c.String(http.StatusOK, "readonly")
			}
			return c.String(http.StatusOK, "control")
		})
		return e
	}

	req := httptest.NewRequest(http.MethodPost, "/api/v1/devices/a-1/actions/tap", nil)
	rec := httptest.NewRecorder()
	newServer(TokenRoleObserver).ServeHTTP(rec, req)
	assert.Equal(t, http.StatusForbidden, rec.Code)
	assert.Contains(t, rec.Body.String(), `"readonly"`)

	rec = httptest.NewRecorder()
	newServer(TokenRoleUser).ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/api/v1/devices/a-1/actions/tap", nil))
	assert.Equal(t, http.StatusOK, rec.Code)

	// Streams cannot control devices either: the observer role must mark
	// scrcpy/frames/terminal websockets read-only even with presence disabled.
	for _, path := range []string{
		"/stream/devices/a-1/screen/scrcpy",
		"/stream/devices/a-1/screen/frames",
		"/stream/devices/a-1/terminal",
	} {
		rec = httptest.NewRecorder()
		newServer(TokenRoleObserver).ServeHTTP(rec, httptest.NewRequest(http.MethodGet, path, nil))
		require.Equal(t, http.StatusOK, rec.Code, path)
		assert.Equal(t, "readonly", rec.Body.String(), path)

		rec = httptest.NewRecorder()
		newServer(TokenRoleUser).ServeHTTP(rec, httptest.NewRequest(http.MethodGet, path, nil))
		require.Equal(t, http.StatusOK, rec.Code, path)
		assert.Equal(t, "control", rec.Body.String(), path)
	}
}

func TestTokenRoleUpdateAndReset(t *testing.T) {
	isolateConfig(t)
	created, err := createAPIToken("CI", TokenRoleUser)
	require.NoError(t, err)

	updated, err := updateAPITokenRole(created.ID, TokenRoleObserver)
	require.NoError(t, err)
	assert.Equal(t, TokenRoleObserver, updated.Role)

	rotated, err := resetAPIToken(created.ID)
	require.NoError(t, err)
	assert.NotEqual(t, created.Token, rotated.Token)
	assert.Equal(t, TokenRoleObserver, rotated.Role)
	_, ok, err := findAPIToken(created.Token)
	require.NoError(t, err)
	assert.False(t, ok)
	_, ok, err = findAPIToken(rotated.Token)
	require.NoError(t, err)
	assert.True(t, ok)
}

func TestApplyUserRoleChangeDowngradesAndKicksStreams(t *testing.T) {
	useTempConfig(t)
	const deviceID = "a-user-role-change"
	t.Cleanup(func() { presenceManagerInstance.ReleaseDevice(deviceID) })

	alice, err := ensureUserToken(Identity{ID: "login:alice", Name: "Alice"})
	require.NoError(t, err)
	identity := requestIdentity{
		Identity:  Identity{ID: alice.ID, Name: alice.Name, TokenRole: alice.Role},
		SessionID: "sess-alice",
		Source:    AuthSourceLogin,
	}
	if _, perr := presenceManagerInstance.Acquire(deviceID, identity, AccessModeControl, false, "ip", "ua"); perr != nil {
		t.Fatalf("acquire failed: %+v", perr)
	}
	kicked := make(chan string, 1)
	unregister := presenceManagerInstance.attachStream(
		&presenceSessionRef{DeviceID: deviceID, SessionID: identity.SessionID},
		func(reason string) { kicked <- reason },
	)
	require.NotNil(t, unregister)
	t.Cleanup(unregister)

	if _, err := updateUserRole(alice.ID, TokenRoleObserver); err != nil {
		t.Fatalf("update role: %v", err)
	}
	mode, ok := presenceManagerInstance.Mode(deviceID, identity.SessionID)
	require.True(t, ok)
	assert.Equal(t, AccessModeReadOnly, mode, "control session must downgrade to observer")
	select {
	case reason := <-kicked:
		assert.Contains(t, reason, "observer")
	case <-time.After(time.Second):
		t.Fatal("open stream was not kicked after role downgrade")
	}
	occ := presenceManagerInstance.Occupancy(deviceID, &Identity{ID: alice.ID}, identity.SessionID)
	assert.False(t, occ.InUse)
	assert.Empty(t, occ.Occupants)
	require.Len(t, occ.Observers, 1)
}

func TestResetUserTokenClosesOnlyTokenSessions(t *testing.T) {
	useTempConfig(t)
	const deviceID = "a-user-token-reset"
	t.Cleanup(func() { presenceManagerInstance.ReleaseDevice(deviceID) })

	alice, err := ensureUserToken(Identity{ID: "login:alice", Name: "Alice"})
	require.NoError(t, err)
	base := Identity{ID: alice.ID, Name: alice.Name, TokenRole: alice.Role}
	tokenIdentity := requestIdentity{Identity: base, SessionID: "sess-token", Source: AuthSourceToken}
	browserIdentity := requestIdentity{Identity: base, SessionID: "sess-browser", Source: AuthSourceLogin}
	if _, perr := presenceManagerInstance.Acquire(deviceID, tokenIdentity, AccessModeControl, false, "ip", "ua"); perr != nil {
		t.Fatalf("token acquire failed: %+v", perr)
	}
	if _, perr := presenceManagerInstance.Acquire(deviceID, browserIdentity, AccessModeControl, false, "ip", "ua"); perr != nil {
		t.Fatalf("browser acquire failed: %+v", perr)
	}
	kicked := make(chan string, 1)
	unregister := presenceManagerInstance.attachStream(
		&presenceSessionRef{DeviceID: deviceID, SessionID: tokenIdentity.SessionID},
		func(reason string) { kicked <- reason },
	)
	require.NotNil(t, unregister)
	t.Cleanup(unregister)

	if _, err := resetUserToken(alice.ID); err != nil {
		t.Fatalf("reset token: %v", err)
	}
	if _, ok := presenceManagerInstance.Mode(deviceID, tokenIdentity.SessionID); ok {
		t.Fatal("token session must be released after token reset")
	}
	select {
	case <-kicked:
	case <-time.After(time.Second):
		t.Fatal("open token stream was not closed after token reset")
	}
	mode, ok := presenceManagerInstance.Mode(deviceID, browserIdentity.SessionID)
	require.True(t, ok, "browser session must survive token reset")
	assert.Equal(t, AccessModeControl, mode)
}

func TestUserFileCacheSeesExternalChange(t *testing.T) {
	useTempConfig(t)
	_, err := ensureUserToken(Identity{ID: "login:alice", Name: "Alice"})
	require.NoError(t, err)

	path := userStorePath()
	external := `{"version":1,"users":{"login:alice":{"id":"login:alice","name":"Alice 2","role":"observer","token":"ua-external-user-token"}}}`
	require.NoError(t, os.WriteFile(path, []byte(external), 0600))
	future := time.Now().Add(time.Minute)
	require.NoError(t, os.Chtimes(path, future, future))

	found, ok, err := findUserToken("ua-external-user-token")
	require.NoError(t, err)
	require.True(t, ok)
	assert.Equal(t, "Alice 2", found.Name)
	assert.Equal(t, TokenRoleObserver, found.Role)
	users, err := listUsers("alice")
	require.NoError(t, err)
	require.Len(t, users, 1)
	assert.Equal(t, "Alice 2", users[0].Name)
}

func TestRoleChangeKicksIdentityStreamsWithoutPresenceSession(t *testing.T) {
	manager := NewPresenceManager(nil)
	t.Cleanup(manager.Close)

	owner := streamOwner{IdentityID: "login:alice", Source: AuthSourceToken}
	kickedRole := false
	unregister := manager.attachIdentityStream(owner, func(reason string) {
		kickedRole = reason == "role changed to observer"
	})
	manager.ApplyUserRoleChange("login:alice", TokenRoleObserver)
	assert.True(t, kickedRole, "observer downgrade must close open identity streams")
	unregister()

	kickedReset := false
	unregister = manager.attachIdentityStream(owner, func(reason string) {
		kickedReset = reason == "token reset"
	})
	manager.ReleaseTokenSessions("login:alice")
	assert.True(t, kickedReset, "token reset must close open token streams")
	unregister()
}
