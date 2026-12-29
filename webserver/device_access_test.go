package webserver

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/labstack/echo/v4"
	"github.com/mark3labs/mcp-go/client"
	"github.com/mark3labs/mcp-go/mcp"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/uiautodev/uiautodev/webserver/cluster"
	"github.com/uiautodev/uiautodev/webserver/device"
)

// preserveHideRemoteAndroid saves and restores the process-wide hide switch
// because server configs set it during construction.
func preserveHideRemoteAndroid(t *testing.T) {
	t.Helper()
	previous := device.RemoteAndroidHidden()
	t.Cleanup(func() { device.SetHideRemoteAndroid(previous) })
}

func TestDeviceAccessFilterAllowed(t *testing.T) {
	tests := []struct {
		name      string
		whitelist []string
		blacklist []string
		id        string
		want      bool
	}{
		{name: "empty filter allows all", id: "a-x", want: true},
		{name: "whitelist hit", whitelist: []string{"a-x", "i-y"}, id: "i-y", want: true},
		{name: "whitelist miss", whitelist: []string{"a-x"}, id: "a-z", want: false},
		{name: "blacklist hit without whitelist", blacklist: []string{"a-x"}, id: "a-x", want: false},
		{name: "blacklist miss without whitelist", blacklist: []string{"a-x"}, id: "a-z", want: true},
		{name: "blacklist wins over whitelist", whitelist: []string{"a-x"}, blacklist: []string{"a-x"}, id: "a-x", want: false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			filter := newDeviceAccessFilter(tt.whitelist, tt.blacklist)
			assert.Equal(t, tt.want, filter.Allowed(tt.id))
			assert.Equal(t, len(tt.whitelist) > 0 || len(tt.blacklist) > 0, filter.Restricted())
		})
	}

	var nilFilter *DeviceAccessFilter
	assert.True(t, nilFilter.Allowed("a-x"))
	assert.False(t, nilFilter.Restricted())
}

func TestDeviceAccessFilterListsRemoteAndroidByDefault(t *testing.T) {
	filter := newDeviceAccessFilter(nil, nil)
	for _, id := range []string{
		"a-192.168.1.2:5555",
		"a-host.local:5555",
		"a-R58M12345",
		"a-emulator-5554",
		"i-192.168.1.2:5555",
		"d-demo",
		"r-slave-a-10.0.0.1:5555",
		"r-slave-r-nested-a-10.0.0.1:5555",
	} {
		assert.True(t, filter.Allowed(id), "%s should remain visible by default", id)
	}

	filter.hideRemote = true
	for _, id := range []string{"a-192.168.1.2:5555", "a-host.local:5555"} {
		assert.False(t, filter.Allowed(id), "%s should be hidden when hideRemote is set", id)
	}
	for _, id := range []string{
		"a-R58M12345",
		"a-emulator-5554",
		"i-192.168.1.2:5555",
		"r-slave-a-10.0.0.1:5555",
	} {
		assert.True(t, filter.Allowed(id), "%s should remain visible when hideRemote is set", id)
	}

	allowed := newDeviceAccessFilter([]string{"a-192.168.1.2:5555"}, nil)
	allowed.hideRemote = true
	assert.False(t, allowed.Allowed("a-192.168.1.2:5555"), "whitelist must not bypass remote hiding")
}

func TestDeviceAccessFilterAppliesListsToClusterRemoteDevices(t *testing.T) {
	const remoteID = "r-slave-a-10.0.0.1:5555"

	blacklisted := newDeviceAccessFilter(nil, []string{remoteID})
	assert.False(t, blacklisted.Allowed(remoteID), "blacklist must hide a cluster remote device")

	whitelisted := newDeviceAccessFilter([]string{"a-SERIAL", remoteID}, nil)
	assert.True(t, whitelisted.Allowed(remoteID), "whitelist must allow a cluster remote device")
	assert.False(t, whitelisted.Allowed("r-other-a-10.0.0.2:5555"), "whitelist still hides other remote devices")
}

func TestDesktopAudienceListsRemoteAndroidDevicesByDefault(t *testing.T) {
	useTempConfig(t)
	useAudience(t, AudienceDesktop)
	preserveHideRemoteAndroid(t)

	e := CreateEchoServerWithConfig(ServerConfig{
		DisableDeviceListing: true,
		DisablePluginAuth:    true,
		Audience:             AudienceDesktop,
	})
	assert.False(t, device.RemoteAndroidHidden(), "desktop must list network Android devices")

	rec := httptest.NewRecorder()
	e.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/v1/devices/a-192.168.1.2:5555/meta", nil))
	assert.Equal(t, http.StatusOK, rec.Code, "desktop access filter must allow network Android devices")
}

func TestServerAudienceListsRemoteAndroidDevicesByDefault(t *testing.T) {
	useTempConfig(t)
	useAudience(t, AudienceServer)
	preserveHideRemoteAndroid(t)

	e := CreateEchoServerWithConfig(ServerConfig{
		DisableDeviceListing: true,
		DisablePluginAuth:    true,
		Audience:             AudienceServer,
	})
	assert.False(t, device.RemoteAndroidHidden(), "standalone server must list network Android devices by default")

	rec := httptest.NewRecorder()
	e.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/v1/devices/a-192.168.1.2:5555/meta", nil))
	assert.Equal(t, http.StatusOK, rec.Code, "server access filter must allow network Android devices by default")
}

func TestServerAudienceHidesRemoteAndroidDevicesWhenDisabled(t *testing.T) {
	useTempConfig(t)
	useAudience(t, AudienceServer)
	preserveHideRemoteAndroid(t)

	e := CreateEchoServerWithConfig(ServerConfig{
		DisableDeviceListing: true,
		DisablePluginAuth:    true,
		Audience:             AudienceServer,
		HideRemote:           true,
	})
	assert.True(t, device.RemoteAndroidHidden(), "HideRemote must hide network Android devices")

	rec := httptest.NewRecorder()
	e.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/v1/devices/a-192.168.1.2:5555/meta", nil))
	assert.Equal(t, http.StatusForbidden, rec.Code, "HideRemote must hide network Android devices")
}

func TestDeviceAccessMiddlewareRejectsRemoteAndroidWhenHidden(t *testing.T) {
	useTempConfig(t)
	preserveHideRemoteAndroid(t)
	e := CreateEchoServerWithConfig(ServerConfig{
		DisablePluginAuth: true,
		Audience:          AudienceServer,
		DeviceAccess:      newDeviceAccessFilter(nil, nil),
		HideRemote:        true,
	})
	for _, path := range []string{
		"/api/v1/devices/a-192.168.1.2:5555",
		"/api/v1/devices/a-host.local:5555",
	} {
		rec := httptest.NewRecorder()
		e.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, path, nil))
		assert.Equal(t, http.StatusForbidden, rec.Code, path)
	}

	// A cluster remote device whose slave-local ID is a network Android serial
	// must pass the filter and reach the handler instead of being rejected.
	rec := httptest.NewRecorder()
	e.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/v1/devices/r-slave-a-10.0.0.1:5555", nil))
	assert.NotEqual(t, http.StatusForbidden, rec.Code, "cluster remote device must not be hidden by hideRemote")
}

func TestDeviceAccessMiddlewarePublishesDefaultFilter(t *testing.T) {
	e := echo.New()
	e.Use(deviceAccessMiddleware(newDeviceAccessFilter(nil, nil)))
	e.GET("/check", func(c echo.Context) error {
		filter := deviceFilterFromContext(c.Request().Context())
		if filter == nil {
			return c.String(http.StatusInternalServerError, "missing filter")
		}
		if !filter.Allowed("a-192.168.1.2:5555") {
			return c.String(http.StatusInternalServerError, "remote device hidden")
		}
		if !filter.Allowed("r-slave-a-10.0.0.1:5555") {
			return c.String(http.StatusInternalServerError, "cluster remote device hidden")
		}
		return c.String(http.StatusOK, "ok")
	})
	rec := httptest.NewRecorder()
	e.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/check", nil))
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
}

func TestLoadDeviceAccessFilter(t *testing.T) {
	dir := t.TempDir()
	whitelistPath := filepath.Join(dir, "whitelist.txt")
	require.NoError(t, os.WriteFile(whitelistPath, []byte(
		"# whitelisted devices\n\na-SERIAL\r\ni-UDID # inline comment\na-SERIAL\n"), 0o600))
	blacklistPath := filepath.Join(dir, "blacklist.txt")
	require.NoError(t, os.WriteFile(blacklistPath, []byte("i-UDID\n"), 0o600))

	filter, err := LoadDeviceAccessFilter(whitelistPath, blacklistPath)
	require.NoError(t, err)
	whitelist, blacklist := filter.counts()
	assert.Equal(t, 2, whitelist, "duplicate IDs are folded into one entry")
	assert.Equal(t, 1, blacklist)
	assert.True(t, filter.Allowed("a-SERIAL"))
	assert.False(t, filter.Allowed("i-UDID"), "blacklist wins over whitelist")
	assert.False(t, filter.Allowed("h-OTHER"), "whitelist is exclusive")

	_, err = LoadDeviceAccessFilter(filepath.Join(dir, "missing.txt"), "")
	require.Error(t, err, "an unreadable list must fail the start")

	// Blacklist-only configuration from files keeps every other device available.
	filter, err = LoadDeviceAccessFilter("", blacklistPath)
	require.NoError(t, err)
	assert.False(t, filter.Allowed("i-UDID"))
	assert.True(t, filter.Allowed("a-SERIAL"))
}

func TestDeviceAccessMiddlewareRejectsHiddenDevices(t *testing.T) {
	e := newDeviceAccessTestServer(t, newDeviceAccessFilter([]string{"d-demo"}, nil))
	// The allowed request below auto-acquires a presence session for the demo
	// device; release it so later tests do not see it as busy.
	t.Cleanup(func() { presenceManagerInstance.ReleaseDevice("d-demo") })

	denied := []struct {
		method string
		path   string
	}{
		{http.MethodGet, "/api/v1/devices/a-hidden"},
		{http.MethodPut, "/api/v1/devices/a-hidden/presence"},
		{http.MethodGet, "/stream/devices/a-hidden/screen/frames"},
		{http.MethodPost, "/proxy/devices/a-hidden/tcp:8100/status"},
	}
	for _, tt := range denied {
		req := httptest.NewRequest(tt.method, tt.path, nil)
		rec := httptest.NewRecorder()
		e.ServeHTTP(rec, req)
		assert.Equal(t, http.StatusForbidden, rec.Code, "%s %s", tt.method, tt.path)
	}

	req := httptest.NewRequest(http.MethodGet, "/api/v1/devices/d-demo", nil)
	rec := httptest.NewRecorder()
	e.ServeHTTP(rec, req)
	assert.Equal(t, http.StatusOK, rec.Code, "an allowed device must stay reachable")
}

func TestDeviceListHidesFilteredDevices(t *testing.T) {
	hidden := newDeviceAccessTestServer(t, newDeviceAccessFilter([]string{"i-none"}, nil))
	rec := httptest.NewRecorder()
	hidden.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/v1/devices?platform=demo", nil))
	require.Equal(t, http.StatusOK, rec.Code)
	var hiddenBody struct {
		Data []APIDevice `json:"data"`
	}
	require.NoError(t, json.NewDecoder(rec.Body).Decode(&hiddenBody))
	ids := deviceIDs(hiddenBody.Data)
	assert.NotContains(t, ids, "d-demo")

	visible := newDeviceAccessTestServer(t, newDeviceAccessFilter([]string{"d-demo"}, nil))
	rec = httptest.NewRecorder()
	visible.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/v1/devices?platform=demo", nil))
	require.Equal(t, http.StatusOK, rec.Code)
	var visibleBody struct {
		Data []APIDevice `json:"data"`
	}
	require.NoError(t, json.NewDecoder(rec.Body).Decode(&visibleBody))
	assert.Contains(t, deviceIDs(visibleBody.Data), "d-demo")
}

func TestClusterSnapshotHidesFilteredDevices(t *testing.T) {
	resetClusterSnapshotCache()
	t.Cleanup(resetClusterSnapshotCache)

	e := newDeviceAccessTestServer(t, newDeviceAccessFilter(nil, []string{"d-demo"}))
	rec := httptest.NewRecorder()
	e.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/v1/cluster/devices", nil))
	require.Equal(t, http.StatusOK, rec.Code)
	var body struct {
		Data cluster.Snapshot `json:"data"`
	}
	require.NoError(t, json.NewDecoder(rec.Body).Decode(&body))
	for _, dev := range body.Data.Devices {
		assert.NotEqual(t, "d-demo", dev.ID, "a denied device must not be reported to an upstream master")
	}
}

func TestMCPDeviceAccessFilter(t *testing.T) {
	deniedCtx := context.WithValue(context.Background(), deviceAccessFilterContextKey{},
		newDeviceAccessFilter(nil, []string{"d-demo"}))

	devices := listDevicesByPlatform(deniedCtx, []device.DeviceType{device.Demo})
	assert.NotContains(t, devices["demo"], "d-demo")

	request := mcp.CallToolRequest{Params: mcp.CallToolParams{
		Name:      "get_device_info",
		Arguments: map[string]any{argDeviceID: "d-demo"},
	}}
	_, err := getDeviceFromArgs(deniedCtx, request)
	require.Error(t, err, "MCP must refuse a device hidden by the filter")

	remoteFilter := newDeviceAccessFilter(nil, nil)
	remoteFilter.hideRemote = true
	remoteCtx := context.WithValue(context.Background(), deviceAccessFilterContextKey{}, remoteFilter)
	remoteRequest := mcp.CallToolRequest{Params: mcp.CallToolParams{
		Name:      "get_device_info",
		Arguments: map[string]any{argDeviceID: "a-192.168.1.2:5555"},
	}}
	_, err = getDeviceFromArgs(remoteCtx, remoteRequest)
	require.Error(t, err, "MCP must refuse a network Android device when hideRemote is set")

	allowedCtx := context.WithValue(context.Background(), deviceAccessFilterContextKey{},
		newDeviceAccessFilter([]string{"d-demo"}, nil))
	d, err := getDeviceFromArgs(allowedCtx, request)
	require.NoError(t, err)
	assert.Equal(t, "d-demo", d.Info().ID)

	gate := newMCPToolGate()
	result, err := gate.middleware()(func(context.Context, mcp.CallToolRequest) (*mcp.CallToolResult, error) {
		return mcp.NewToolResultText("ok"), nil
	})(deniedCtx, request)
	require.NoError(t, err)
	require.NotNil(t, result)
	assert.True(t, result.IsError)
}

func TestMCPListAvailableDevicesRespectsAccessFilter(t *testing.T) {
	useTempConfig(t)
	useSyntheticDevices(t)
	token, err := createAPIToken("mcp-access", TokenRoleAdmin)
	require.NoError(t, err)

	const visible = "d-demo"
	const hidden = "d-demo-hidden"
	identity := requestIdentity{
		Identity: Identity{ID: "token:" + token.ID, Name: token.Name},
		Source:   AuthSourceToken,
	}
	presenceManagerInstance.ReleaseDevice(visible)
	presenceManagerInstance.ReleaseDevice(hidden)
	t.Cleanup(func() {
		presenceManagerInstance.ReleaseDevice(visible)
		presenceManagerInstance.ReleaseDevice(hidden)
	})
	// Seed sessions for both devices directly; the listing must still hide the
	// blacklisted one instead of trusting that acquire was the only entry path.
	_, perr := presenceManagerInstance.Acquire(visible, identity, AccessModeControl, false, "ip", "ua")
	require.Nil(t, perr)
	_, perr = presenceManagerInstance.Acquire(hidden, identity, AccessModeControl, false, "ip", "ua")
	require.Nil(t, perr)

	e := newDeviceAccessTestServer(t, newDeviceAccessFilter(nil, []string{hidden}))
	server := httptest.NewServer(e)
	defer server.Close()

	c, err := client.NewStreamableHttpClient(server.URL + "/mcp/http?token=" + token.Token)
	require.NoError(t, err)
	defer c.Close()

	ctx := context.Background()
	require.NoError(t, c.Start(ctx))
	_, err = c.Initialize(ctx, mcp.InitializeRequest{Params: mcp.InitializeParams{
		ProtocolVersion: mcp.LATEST_PROTOCOL_VERSION,
		ClientInfo:      mcp.Implementation{Name: "access-test", Version: "1.0.0"},
	}})
	require.NoError(t, err)

	list, err := c.CallTool(ctx, mcp.CallToolRequest{Params: mcp.CallToolParams{
		Name: "list_available_devices",
	}})
	require.NoError(t, err)
	text, ok := list.Content[0].(mcp.TextContent)
	require.True(t, ok)
	var body struct {
		Devices []mcpAvailableDevice `json:"devices"`
	}
	require.NoError(t, json.Unmarshal([]byte(text.Text), &body))
	var ids []string
	for _, entry := range body.Devices {
		ids = append(ids, entry.DeviceID)
	}
	assert.Contains(t, ids, visible, "an acquired, allowed device is listed")
	assert.NotContains(t, ids, hidden, "MCP must not expose a denied device")

	info, err := c.CallTool(ctx, mcp.CallToolRequest{Params: mcp.CallToolParams{
		Name:      "get_device_info",
		Arguments: map[string]any{argDeviceID: hidden},
	}})
	require.NoError(t, err)
	assert.True(t, info.IsError, "MCP must refuse to operate on a denied device")
}

func TestPresenceSnapshotHidesFilteredDevices(t *testing.T) {
	useTempConfig(t)
	useAudience(t, AudienceServer)

	const hidden = "a-access-hidden"
	const visible = "d-demo"
	identity := testIdentity("anon:access", "sess-access")
	// Start from a clean slate: earlier tests may have left sessions on the
	// shared presence manager.
	presenceManagerInstance.ReleaseDevice(hidden)
	presenceManagerInstance.ReleaseDevice(visible)
	_, perr := presenceManagerInstance.Acquire(hidden, identity, AccessModeControl, false, "ip", "ua")
	require.Nil(t, perr)
	_, perr = presenceManagerInstance.Acquire(visible, identity, AccessModeControl, false, "ip", "ua")
	require.Nil(t, perr)
	t.Cleanup(func() {
		presenceManagerInstance.ReleaseDevice(hidden)
		presenceManagerInstance.ReleaseDevice(visible)
	})

	e := newDeviceAccessTestServer(t, newDeviceAccessFilter(nil, []string{hidden}))
	rec := httptest.NewRecorder()
	e.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/v1/presence", nil))
	require.Equal(t, http.StatusOK, rec.Code)
	var body struct {
		Data struct {
			Devices map[string]Occupancy `json:"devices"`
		} `json:"data"`
	}
	require.NoError(t, json.NewDecoder(rec.Body).Decode(&body))
	assert.NotContains(t, body.Data.Devices, hidden)
	assert.Contains(t, body.Data.Devices, visible)
}

// newDeviceAccessTestServer builds a server with the given filter. The
// DisablePluginAuth global follows the last created server, so reset it to keep
// later tests in the package unaffected.
func newDeviceAccessTestServer(t *testing.T, filter *DeviceAccessFilter) *echo.Echo {
	t.Helper()
	e := CreateEchoServerWithConfig(ServerConfig{
		DisablePluginAuth: true,
		Audience:          AudienceServer,
		DeviceAccess:      filter,
	})
	t.Cleanup(func() { managementAuthDisabled = false })
	return e
}

func deviceIDs(devices []APIDevice) []string {
	ids := make([]string, 0, len(devices))
	for _, dev := range devices {
		ids = append(ids, dev.ID)
	}
	return ids
}

func resetClusterSnapshotCache() {
	snapshotCache.mu.Lock()
	snapshotCache.at = time.Time{}
	snapshotCache.data = cluster.Snapshot{}
	snapshotCache.mu.Unlock()
}
