package webserver

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/labstack/echo/v4"
	"github.com/mark3labs/mcp-go/client"
	"github.com/mark3labs/mcp-go/client/transport"
	"github.com/mark3labs/mcp-go/mcp"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const testMCPAdminID = "mcp:admin"

func testMCPIdentity(id, session string) *requestIdentity {
	return &requestIdentity{
		Identity:  Identity{ID: id, Name: id},
		SessionID: session,
		Source:    AuthSourceMCP,
	}
}

// unnamedMCPIdentity returns an anonymous MCP caller, the shape an anonymous
// browser session gets when it reaches the MCP endpoints without a nickname.
func unnamedMCPIdentity(id, session string) *requestIdentity {
	return &requestIdentity{
		Identity:  Identity{ID: id, Name: "Anonymous", Anonymous: true},
		SessionID: session,
		Source:    AuthSourceAnonymous,
	}
}

func mcpContextWithTestIdentity(identity *requestIdentity) context.Context {
	return context.WithValue(context.Background(), mcpIdentityContextKey{}, identity)
}

func TestMCPTokenRolesControlTakeover(t *testing.T) {
	useTempConfig(t)
	useSyntheticDevices(t)
	cfg := defaultAccessConfig()
	cfg.Presence.Takeover = TakeoverAdmin
	if _, err := setAccessConfig(cfg); err != nil {
		t.Fatalf("save config: %v", err)
	}
	const deviceID = "a-mcp-roles"
	t.Cleanup(func() { presenceManagerInstance.ReleaseDevice(deviceID) })

	bob := testMCPIdentity("anon:bob", "sess-bob")
	if _, perr := mcpEnsureDeviceSession(mcpContextWithTestIdentity(bob), deviceID, true); perr != nil {
		t.Fatalf("bob acquire failed: %+v", perr)
	}

	user := testMCPIdentity("token:user", "sess-user")
	user.TokenRole = TokenRoleUser
	user.Source = AuthSourceToken
	occ, perr := mcpEnsureDeviceSession(mcpContextWithTestIdentity(user), deviceID, true)
	if perr == nil || perr.Code != "device_busy" {
		t.Fatalf("expected device_busy for user token, got %+v", perr)
	}
	if occ.CanTakeover {
		t.Fatalf("user token must not be offered takeover")
	}

	admin := testMCPIdentity("token:admin", "sess-admin")
	admin.TokenRole = TokenRoleAdmin
	admin.Source = AuthSourceToken
	occ, perr = mcpEnsureDeviceSession(mcpContextWithTestIdentity(admin), deviceID, true)
	if perr != nil {
		t.Fatalf("admin token should take over directly, got %+v", perr)
	}
	if occ.State != OccupancyMine {
		t.Fatalf("expected admin to own the device, got %s", occ.State)
	}
	if notice := presenceManagerInstance.Eviction(deviceID, bob.SessionID); notice == nil {
		t.Fatalf("expected bob to be evicted")
	}
}

func TestMCPAdminCannotTakeOverUnderNonePolicy(t *testing.T) {
	useTempConfig(t)
	useSyntheticDevices(t)
	cfg := defaultAccessConfig()
	cfg.Presence.Takeover = TakeoverNone
	if _, err := setAccessConfig(cfg); err != nil {
		t.Fatalf("save config: %v", err)
	}
	const deviceID = "a-mcp-none"
	t.Cleanup(func() { presenceManagerInstance.ReleaseDevice(deviceID) })

	bob := testMCPIdentity("anon:bob", "sess-bob")
	if _, perr := mcpEnsureDeviceSession(mcpContextWithTestIdentity(bob), deviceID, true); perr != nil {
		t.Fatalf("bob acquire failed: %+v", perr)
	}

	admin := testMCPIdentity("token:admin", "sess-admin")
	admin.TokenRole = TokenRoleAdmin
	admin.Source = AuthSourceToken
	occ, perr := mcpEnsureDeviceSession(mcpContextWithTestIdentity(admin), deviceID, true)
	if perr == nil || perr.Code != "device_busy" {
		t.Fatalf("expected device_busy for admin under the none takeover policy, got %+v", perr)
	}
	if occ.CanTakeover {
		t.Fatalf("none takeover policy must not offer admin takeover")
	}

	acquireReq := mcp.CallToolRequest{}
	acquireReq.Params.Name = toolAcquireDevice
	acquireReq.Params.Arguments = map[string]any{
		argDeviceID: deviceID,
		argMode:     string(AccessModeControl),
		argTakeover: true,
	}
	result, err := mcpAcquireDeviceHandler(mcpContextWithTestIdentity(admin), acquireReq)
	require.NoError(t, err)
	assert.True(t, result.IsError)
}

func TestMCPAdminTokenUpgradesReadOnlySession(t *testing.T) {
	useTempConfig(t)
	useSyntheticDevices(t)
	const deviceID = "a-mcp-admin-upgrade"
	t.Cleanup(func() { presenceManagerInstance.ReleaseDevice(deviceID) })

	bob := testMCPIdentity("anon:bob", "sess-bob")
	if _, perr := mcpEnsureDeviceSession(mcpContextWithTestIdentity(bob), deviceID, true); perr != nil {
		t.Fatalf("bob acquire failed: %+v", perr)
	}

	admin := testMCPIdentity("token:admin", "sess-admin")
	admin.TokenRole = TokenRoleAdmin
	admin.Source = AuthSourceToken

	occ, perr := mcpEnsureDeviceSession(mcpContextWithTestIdentity(admin), deviceID, false)
	require.Nil(t, perr)
	require.Equal(t, OccupancyReadOnly, occ.State)

	// A later control tool must upgrade the observer session instead of
	// returning readonly, taking the device over from bob.
	occ, perr = mcpEnsureDeviceSession(mcpContextWithTestIdentity(admin), deviceID, true)
	require.Nil(t, perr)
	require.Equal(t, OccupancyMine, occ.State)
	if notice := presenceManagerInstance.Eviction(deviceID, bob.SessionID); notice == nil {
		t.Fatalf("expected bob to be evicted")
	}
}

func TestMCPPresenceConflictTakeoverAndRelease(t *testing.T) {
	isolateConfig(t)
	useSyntheticDevices(t)
	const deviceID = "a-mcp-conflict"
	t.Cleanup(func() { presenceManagerInstance.ReleaseDevice(deviceID) })

	bob := testMCPIdentity("anon:bob", "sess-bob")
	admin := testMCPIdentity(testMCPAdminID, "sess-admin")
	admin.TokenRole = TokenRoleAdmin
	admin.Source = AuthSourceToken

	bobOcc, perr := mcpEnsureDeviceSession(mcpContextWithTestIdentity(bob), deviceID, true)
	require.Nil(t, perr)
	require.Equal(t, OccupancyMine, bobOcc.State)
	bobSession := bobOcc.SessionID
	require.NotEmpty(t, bobSession)

	// Read-only tools join as an observer.
	adminOcc, perr := mcpEnsureDeviceSession(mcpContextWithTestIdentity(admin), deviceID, false)
	require.Nil(t, perr)
	assert.Equal(t, OccupancyReadOnly, adminOcc.State)
	adminSession := adminOcc.SessionID

	// The admin token is offered takeover while the device is busy.
	snapshot := presenceManagerInstance.Occupancy(deviceID, &admin.Identity, adminSession)
	require.True(t, snapshot.CanTakeover)

	// Explicit takeover moves control to the MCP identity and evicts bob.
	acquireReq := mcp.CallToolRequest{}
	acquireReq.Params.Name = toolAcquireDevice
	acquireReq.Params.Arguments = map[string]any{
		argDeviceID: deviceID,
		argMode:     string(AccessModeControl),
		argTakeover: true,
	}
	acquired, err := mcpAcquireDeviceHandler(mcpContextWithTestIdentity(admin), acquireReq)
	require.NoError(t, err)
	require.False(t, acquired.IsError)
	var acquiredOcc Occupancy
	require.NoError(t, json.Unmarshal([]byte(acquired.Content[0].(mcp.TextContent).Text), &acquiredOcc))
	require.Equal(t, OccupancyMine, acquiredOcc.State)
	adminSession = acquiredOcc.SessionID

	_, _, preemptErr := presenceManagerInstance.ResolveSessionDevice(bobSession, bob.ID)
	require.NotNil(t, preemptErr)
	assert.Equal(t, "preempted", preemptErr.Code)

	// Release frees the device for another identity.
	releaseReq := mcp.CallToolRequest{}
	releaseReq.Params.Name = toolReleaseDevice
	releaseReq.Params.Arguments = map[string]any{argSessionID: adminSession}
	result, err := mcpReleaseDeviceHandler(mcpContextWithTestIdentity(admin), releaseReq)
	require.NoError(t, err)
	require.False(t, result.IsError)

	carol := testMCPIdentity("anon:carol", "sess-carol")
	occ, perr := mcpEnsureDeviceSession(mcpContextWithTestIdentity(carol), deviceID, true)
	require.Nil(t, perr)
	assert.Equal(t, OccupancyMine, occ.State)
}

// TestMCPAcquireDeviceTTL covers the ttl argument of acquire_device: a valid
// duration establishes the same lease as the HTTP API, an omitted ttl keeps an
// active lease (or applies the default 12h lease to a fresh session), and
// invalid values are rejected as tool errors.
func TestMCPAcquireDeviceTTL(t *testing.T) {
	isolateConfig(t)
	useSyntheticDevices(t)
	const deviceID = "a-mcp-ttl"
	t.Cleanup(func() { presenceManagerInstance.ReleaseDevice(deviceID) })

	admin := testMCPIdentity(testMCPAdminID, "sess-admin")
	ctx := mcpContextWithTestIdentity(admin)

	req := mcp.CallToolRequest{}
	req.Params.Name = toolAcquireDevice
	req.Params.Arguments = map[string]any{argDeviceID: deviceID, argTTL: "2h"}

	before := time.Now()
	result, err := mcpAcquireDeviceHandler(ctx, req)
	require.NoError(t, err)
	require.False(t, result.IsError)
	text, ok := result.Content[0].(mcp.TextContent)
	require.True(t, ok, "expected a text result")
	assert.Contains(t, text.Text, `"expires_at"`)

	occ := presenceManagerInstance.Occupancy(deviceID, &admin.Identity, admin.SessionID)
	require.NotNil(t, occ.ExpiresAt)
	assert.WithinDuration(t, before.Add(2*time.Hour), *occ.ExpiresAt, time.Minute)

	// A re-acquire without ttl keeps the lease instead of dropping it.
	req.Params.Arguments = map[string]any{argDeviceID: deviceID}
	_, err = mcpAcquireDeviceHandler(ctx, req)
	require.NoError(t, err)
	occ = presenceManagerInstance.Occupancy(deviceID, &admin.Identity, admin.SessionID)
	require.NotNil(t, occ.ExpiresAt)
	assert.WithinDuration(t, before.Add(2*time.Hour), *occ.ExpiresAt, time.Minute)

	// Invalid, non-positive, above-cap and non-string ttl values are tool errors.
	for _, raw := range []any{"soon", "-1h", "25h", 2} {
		req.Params.Arguments = map[string]any{argDeviceID: deviceID, argTTL: raw}
		_, err = mcpAcquireDeviceHandler(ctx, req)
		require.Errorf(t, err, "ttl %v must be rejected", raw)
	}

	// A fresh acquire without ttl gets the default 12h lease.
	presenceManagerInstance.ReleaseDevice(deviceID)
	before = time.Now()
	req.Params.Arguments = map[string]any{argDeviceID: deviceID}
	result, err = mcpAcquireDeviceHandler(ctx, req)
	require.NoError(t, err)
	require.False(t, result.IsError)
	occ = presenceManagerInstance.Occupancy(deviceID, &admin.Identity, admin.SessionID)
	require.NotNil(t, occ.ExpiresAt)
	assert.WithinDuration(t, before.Add(12*time.Hour), *occ.ExpiresAt, time.Minute)
}

// TestMCPImplicitAcquireHasNoDefaultLease pins the boundary that only explicit
// acquire_device applies the 12h API default: implicit control acquired by
// other MCP tools stays on idle_timeout.
func TestMCPImplicitAcquireHasNoDefaultLease(t *testing.T) {
	isolateConfig(t)
	useSyntheticDevices(t)
	const deviceID = "a-mcp-implicit-default"
	t.Cleanup(func() { presenceManagerInstance.ReleaseDevice(deviceID) })

	admin := testMCPIdentity(testMCPAdminID, "sess-admin")
	before := time.Now()
	occ, perr := mcpEnsureDeviceSession(mcpContextWithTestIdentity(admin), deviceID, true)
	require.Nil(t, perr)
	require.NotNil(t, occ.ExpiresAt)
	assert.WithinDuration(t, before.Add(defaultAccessConfig().Presence.IdleTimeout.Duration()), *occ.ExpiresAt, time.Minute)
}

func TestMCPAcquireTool(t *testing.T) {
	isolateConfig(t)
	useSyntheticDevices(t)
	const deviceID = "a-mcp-acquire"
	t.Cleanup(func() { presenceManagerInstance.ReleaseDevice(deviceID) })

	admin := testMCPIdentity(testMCPAdminID, "sess-admin")
	req := mcp.CallToolRequest{}
	req.Params.Name = toolAcquireDevice
	req.Params.Arguments = map[string]any{argDeviceID: deviceID, argMode: string(AccessModeReadOnly)}

	result, err := mcpAcquireDeviceHandler(mcpContextWithTestIdentity(admin), req)
	require.NoError(t, err)
	require.False(t, result.IsError)
	require.NotEmpty(t, result.Content)
	text, ok := result.Content[0].(mcp.TextContent)
	require.True(t, ok, "expected a text result")
	assert.True(t, strings.Contains(text.Text, `"state":"readonly"`), text.Text)

	// Invalid mode is rejected as a tool error.
	req.Params.Arguments = map[string]any{argDeviceID: deviceID, argMode: "observe"}
	_, err = mcpAcquireDeviceHandler(mcpContextWithTestIdentity(admin), req)
	require.Error(t, err)
}

// TestMCPUnnamedAnonymousCannotOccupy pins the acquire_device rule for MCP
// callers: an anonymous session without a nickname cannot claim control, while
// read-only acquisition still works and a nickname unlocks control.
func TestMCPUnnamedAnonymousCannotOccupy(t *testing.T) {
	isolateConfig(t)
	useSyntheticDevices(t)
	const deviceID = "a-mcp-unnamed"
	t.Cleanup(func() { presenceManagerInstance.ReleaseDevice(deviceID) })

	unnamed := unnamedMCPIdentity("anon:unnamed", "sess-unnamed")
	req := mcp.CallToolRequest{}
	req.Params.Name = toolAcquireDevice
	req.Params.Arguments = map[string]any{argDeviceID: deviceID}

	result, err := mcpAcquireDeviceHandler(mcpContextWithTestIdentity(unnamed), req)
	require.NoError(t, err)
	require.True(t, result.IsError)
	text, ok := result.Content[0].(mcp.TextContent)
	require.True(t, ok, "expected a text result")
	assert.Contains(t, text.Text, `"code":"nickname_required"`)

	// Read-only acquisition is still allowed without a nickname.
	req.Params.Arguments = map[string]any{argDeviceID: deviceID, argMode: string(AccessModeReadOnly)}
	result, err = mcpAcquireDeviceHandler(mcpContextWithTestIdentity(unnamed), req)
	require.NoError(t, err)
	require.False(t, result.IsError)

	// Implicit control tool calls are downgraded to observation too: the
	// session already exists as read-only, so control requests are refused.
	presenceManagerInstance.ReleaseDevice(deviceID)
	_, ensureErr := mcpEnsureDeviceSession(mcpContextWithTestIdentity(unnamed), deviceID, true)
	require.NotNil(t, ensureErr)
	assert.Equal(t, "nickname_required", ensureErr.Code)

	// Once the session carries a nickname control acquisition succeeds.
	unnamed.Nickname = "Alice"
	req.Params.Arguments = map[string]any{argDeviceID: deviceID}
	result, err = mcpAcquireDeviceHandler(mcpContextWithTestIdentity(unnamed), req)
	require.NoError(t, err)
	require.False(t, result.IsError)
	occ := presenceManagerInstance.Occupancy(deviceID, &unnamed.Identity, unnamed.SessionID)
	assert.Equal(t, OccupancyMine, occ.State)
}

// TestMCPPresenceRejectsUnknownDevice keeps acquire_device and implicit tool
// sessions from claiming a device that no platform manager can enumerate.
func TestMCPPresenceRejectsUnknownDevice(t *testing.T) {
	useTempConfig(t)
	const deviceID = "d-missing"
	t.Cleanup(func() { presenceManagerInstance.ReleaseDevice(deviceID) })

	admin := testMCPIdentity(testMCPAdminID, "sess-admin")
	ctx := mcpContextWithTestIdentity(admin)

	req := mcp.CallToolRequest{}
	req.Params.Name = toolAcquireDevice
	req.Params.Arguments = map[string]any{argDeviceID: deviceID}
	result, err := mcpAcquireDeviceHandler(ctx, req)
	require.NoError(t, err)
	require.True(t, result.IsError)
	text := result.Content[0].(mcp.TextContent).Text
	assert.Contains(t, text, "device_not_found")

	if _, ok := presenceManagerInstance.Snapshot(nil, "")[deviceID]; ok {
		t.Fatal("a rejected MCP acquire must not leave a presence session behind")
	}
}

func TestMCPPresenceDisabled(t *testing.T) {
	isolateConfig(t)
	cfg := defaultAccessConfig()
	cfg.Presence.Enabled = false
	_, err := setAccessConfig(cfg)
	require.NoError(t, err)

	admin := testMCPIdentity(testMCPAdminID, "sess-admin")
	occ, perr := mcpEnsureDeviceSession(mcpContextWithTestIdentity(admin), "a-mcp-disabled", true)
	require.Nil(t, perr)
	assert.Equal(t, OccupancyFree, occ.State)
}

func TestMCPObserverDeniedControlWhenPresenceDisabled(t *testing.T) {
	isolateConfig(t)
	cfg := defaultAccessConfig()
	cfg.Presence.Enabled = false
	_, err := setAccessConfig(cfg)
	require.NoError(t, err)

	observer := testMCPIdentity("token:observer", "sess-observer")
	observer.TokenRole = TokenRoleObserver
	observer.Source = AuthSourceToken
	ctx := mcpContextWithTestIdentity(observer)

	gate := newMCPToolGate()
	gate.register(mcp.NewTool("tap"))
	wrapped := gate.middleware()(func(context.Context, mcp.CallToolRequest) (*mcp.CallToolResult, error) {
		return mcp.NewToolResultText("ok"), nil
	})
	req := mcp.CallToolRequest{}
	req.Params.Name = "tap"
	req.Params.Arguments = map[string]any{argDeviceID: "a-mcp-observer-disabled"}
	result, err := wrapped(ctx, req)
	require.NoError(t, err)
	require.True(t, result.IsError)
	assert.Contains(t, result.Content[0].(mcp.TextContent).Text, `"code":"session_required"`)

	acquire := mcp.CallToolRequest{}
	acquire.Params.Name = toolAcquireDevice
	acquire.Params.Arguments = map[string]any{argDeviceID: "a-mcp-observer-disabled", argMode: string(AccessModeControl)}
	result, err = mcpAcquireDeviceHandler(ctx, acquire)
	require.NoError(t, err)
	require.True(t, result.IsError)
	assert.Contains(t, result.Content[0].(mcp.TextContent).Text, `"code":"readonly"`)
}

func TestMCPToolGateClassification(t *testing.T) {
	gate := newMCPToolGate()
	gate.register(mcp.NewTool("screenshot", mcp.WithReadOnlyHintAnnotation(true)))
	gate.register(mcp.NewTool("tap"))
	gate.register(mcp.NewTool(toolAcquireDevice))
	gate.register(mcp.NewTool(toolReleaseDevice))

	assert.True(t, gate.isReadOnly("screenshot"))
	assert.False(t, gate.isReadOnly("tap"))
	assert.True(t, gate.isSkipped(toolAcquireDevice))
	assert.True(t, gate.isSkipped(toolReleaseDevice))
	assert.False(t, gate.isSkipped("tap"))
}

func TestMCPToolsIncludePresenceTools(t *testing.T) {
	mux := buildSSEServer(false)
	req := httptest.NewRequest(http.MethodGet, "/mcp/tools", nil)
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, req)
	require.Equal(t, http.StatusOK, rec.Code)

	var body struct {
		Data []struct {
			Name string `json:"name"`
		} `json:"data"`
	}
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &body))
	names := make([]string, 0, len(body.Data))
	for _, tool := range body.Data {
		names = append(names, tool.Name)
	}
	assert.Contains(t, names, toolAcquireDevice)
	assert.Contains(t, names, toolReleaseDevice)
}

// TestRequireIdentityDoesNotBlockAPIToken keeps require_identity from locking
// out legitimate MCP clients: an API token is an identity source of its own and
// the token middleware runs before the identity middleware.
func TestRequireIdentityDoesNotBlockAPIToken(t *testing.T) {
	useTempConfig(t)
	token, err := createAPIToken("required", TokenRoleAdmin)
	require.NoError(t, err)

	cfg := defaultAccessConfig()
	cfg.Auth.RequireIdentity = true
	_, err = setAccessConfig(cfg)
	require.NoError(t, err)

	e := echo.New()
	e.Use(apiTokenAuthMiddleware())
	e.Use(identityMiddleware())
	e.GET("/api/v1/devices", func(c echo.Context) error {
		return c.NoContent(http.StatusOK)
	})
	e.POST("/mcp/http", func(c echo.Context) error {
		identity, ok := identityFrom(c)
		if !ok {
			return c.JSON(http.StatusInternalServerError, map[string]any{"error": "no identity"})
		}
		return c.JSON(http.StatusOK, map[string]string{"id": identity.ID})
	})

	apiReq := httptest.NewRequest(http.MethodGet, "/api/v1/devices", nil)
	apiRec := httptest.NewRecorder()
	e.ServeHTTP(apiRec, apiReq)
	require.Equal(t, http.StatusUnauthorized, apiRec.Code, apiRec.Body.String())

	mcpReq := httptest.NewRequest(http.MethodPost, "/mcp/http", strings.NewReader("{}"))
	mcpReq.Header.Set("Authorization", "Bearer "+token.Token)
	mcpRec := httptest.NewRecorder()
	e.ServeHTTP(mcpRec, mcpReq)
	require.Equal(t, http.StatusOK, mcpRec.Code, mcpRec.Body.String())

	var body map[string]string
	require.NoError(t, json.Unmarshal(mcpRec.Body.Bytes(), &body))
	assert.Equal(t, "token:"+token.ID, body["id"])
}

// TestMCPToolGateRejectsControlToolsOverTransport covers the gate end to end: a
// control tool called from the real streamable HTTP transport must fail with
// device_busy when another identity holds the device and with readonly when the
// MCP session is observing.
func TestMCPToolGateRejectsControlToolsOverTransport(t *testing.T) {
	isolateConfig(t)
	useSyntheticDevices(t)
	token, err := createAPIToken("u1u-gate", TokenRoleUser)
	require.NoError(t, err)
	const deviceID = "a-mcp-gate"
	t.Cleanup(func() {
		_ = deleteAPIToken(token.ID)
		presenceManagerInstance.ReleaseDevice(deviceID)
	})

	e := echo.New()
	e.Use(apiTokenAuthMiddleware())
	e.Use(identityMiddleware())
	e.Any("/mcp/*", echo.WrapHandler(buildSSEServer(false)))
	srv := httptest.NewServer(e)
	defer srv.Close()

	mcpClient, err := client.NewStreamableHttpClient(
		srv.URL+"/mcp/http",
		transport.WithHTTPHeaders(map[string]string{"Authorization": "Bearer " + token.Token}),
	)
	require.NoError(t, err)

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	require.NoError(t, mcpClient.Start(ctx))
	_, err = mcpClient.Initialize(ctx, mcp.InitializeRequest{
		Params: mcp.InitializeParams{
			ProtocolVersion: mcp.LATEST_PROTOCOL_VERSION,
			ClientInfo:      mcp.Implementation{Name: "presence-gate-test", Version: "1.0.0"},
		},
	})
	require.NoError(t, err)

	tap := mcp.CallToolRequest{}
	tap.Params.Name = "tap"
	tap.Params.Arguments = map[string]any{argDeviceID: deviceID, "x": 1.0, "y": 2.0}

	// Without an acquired session a device tool is refused.
	result, err := mcpClient.CallTool(ctx, tap)
	require.NoError(t, err)
	require.True(t, result.IsError, "tap without a session must be refused: %+v", result.Content)
	assert.Contains(t, result.Content[0].(mcp.TextContent).Text, `"code":"session_required"`)

	// Acquire a read-only session and pass its session_id to the control tool.
	acquire := mcp.CallToolRequest{}
	acquire.Params.Name = toolAcquireDevice
	acquire.Params.Arguments = map[string]any{argDeviceID: deviceID, argMode: string(AccessModeReadOnly)}
	acquired, err := mcpClient.CallTool(ctx, acquire)
	require.NoError(t, err)
	require.False(t, acquired.IsError, acquired.Content)
	var occ Occupancy
	require.NoError(t, json.Unmarshal([]byte(acquired.Content[0].(mcp.TextContent).Text), &occ))
	require.NotEmpty(t, occ.SessionID)
	tap.Params.Arguments = map[string]any{argSessionID: occ.SessionID, "x": 1.0, "y": 2.0}

	result, err = mcpClient.CallTool(ctx, tap)
	require.NoError(t, err)
	require.True(t, result.IsError, "an observer must not control the device: %+v", result.Content)
	assert.Contains(t, result.Content[0].(mcp.TextContent).Text, `"code":"readonly"`)

	openURL := mcp.CallToolRequest{}
	openURL.Params.Name = "open_url"
	openURL.Params.Arguments = map[string]any{argSessionID: occ.SessionID, "url": "https://example.com"}
	result, err = mcpClient.CallTool(ctx, openURL)
	require.NoError(t, err)
	require.True(t, result.IsError, "open_url is a control tool and must reject an observer: %+v", result.Content)
	assert.Contains(t, result.Content[0].(mcp.TextContent).Text, `"code":"readonly"`)
}

// TestMCPLoginIdentityEnforcesPresence guards the regression where only token
// requests carried an MCP identity: a login user used to bypass occupancy and
// could control a device another identity was using.
func TestMCPLoginIdentityEnforcesPresence(t *testing.T) {
	isolateConfig(t)
	useSyntheticDevices(t)
	const deviceID = "a-mcp-login-gate"
	t.Cleanup(func() { presenceManagerInstance.ReleaseDevice(deviceID) })

	e := echo.New()
	// Stand-in for the login middleware, which only sets "username".
	e.Use(func(next echo.HandlerFunc) echo.HandlerFunc {
		return func(c echo.Context) error {
			c.Set("username", "alice")
			return next(c)
		}
	})
	e.Use(identityMiddleware())
	e.Use(mcpIdentityMiddleware())
	e.Any("/mcp/*", echo.WrapHandler(buildSSEServer(false)))
	srv := httptest.NewServer(e)
	defer srv.Close()

	mcpClient, err := client.NewStreamableHttpClient(srv.URL + "/mcp/http")
	require.NoError(t, err)

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	require.NoError(t, mcpClient.Start(ctx))
	_, err = mcpClient.Initialize(ctx, mcp.InitializeRequest{
		Params: mcp.InitializeParams{
			ProtocolVersion: mcp.LATEST_PROTOCOL_VERSION,
			ClientInfo:      mcp.Implementation{Name: "login-presence-test", Version: "1.0.0"},
		},
	})
	require.NoError(t, err)

	bob := testIdentity("anon:bob", "sess-bob")
	_, perr := presenceManagerInstance.Acquire(deviceID, bob, AccessModeControl, false, "ip", "ua")
	require.Nil(t, perr)

	acquire := mcp.CallToolRequest{}
	acquire.Params.Name = toolAcquireDevice
	acquire.Params.Arguments = map[string]any{argDeviceID: deviceID, argMode: string(AccessModeControl)}
	result, err := mcpClient.CallTool(ctx, acquire)
	require.NoError(t, err)
	require.True(t, result.IsError, "a login MCP caller must not bypass device occupancy: %+v", result.Content)
	assert.Contains(t, result.Content[0].(mcp.TextContent).Text, `"code":"device_busy"`)
}

// TestMCPToolCallCarriesIdentity exercises the real streamable HTTP transport to
// make sure the identity injected by the API token middleware reaches tool
// handlers.
func TestMCPToolCallCarriesIdentity(t *testing.T) {
	isolateConfig(t)
	useSyntheticDevices(t)
	token, err := createAPIToken("e2e", TokenRoleUser)
	require.NoError(t, err)
	const deviceID = "a-mcp-e2e"
	t.Cleanup(func() {
		_ = deleteAPIToken(token.ID)
		presenceManagerInstance.ReleaseDevice(deviceID)
	})

	e := echo.New()
	e.Use(apiTokenAuthMiddleware())
	e.Use(identityMiddleware())
	e.Any("/mcp/*", echo.WrapHandler(buildSSEServer(false)))
	srv := httptest.NewServer(e)
	defer srv.Close()

	mcpClient, err := client.NewStreamableHttpClient(
		srv.URL+"/mcp/http",
		transport.WithHTTPHeaders(map[string]string{"Authorization": "Bearer " + token.Token}),
	)
	require.NoError(t, err)

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	require.NoError(t, mcpClient.Start(ctx))
	_, err = mcpClient.Initialize(ctx, mcp.InitializeRequest{
		Params: mcp.InitializeParams{
			ProtocolVersion: mcp.LATEST_PROTOCOL_VERSION,
			ClientInfo:      mcp.Implementation{Name: "presence-test", Version: "1.0.0"},
		},
	})
	require.NoError(t, err)

	request := mcp.CallToolRequest{}
	request.Params.Name = toolAcquireDevice
	request.Params.Arguments = map[string]any{argDeviceID: deviceID}
	result, err := mcpClient.CallTool(ctx, request)
	require.NoError(t, err)
	require.False(t, result.IsError, result.Content)

	occ := presenceManagerInstance.Occupancy(deviceID, &Identity{ID: "token:" + token.ID}, hashShort(token.Token))
	assert.Equal(t, OccupancyMine, occ.State)
}
