package webserver

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// useAudience sets the process audience for a test and restores the previous
// one, so desktop-specific tests do not leak presence settings into each other.
func useAudience(t *testing.T, audience Audience) {
	t.Helper()
	previous := currentAudience()
	SetAudience(audience)
	t.Cleanup(func() { SetAudience(previous) })
}

// The desktop app is a single-user client: device presence is always off there,
// even when the stored configuration enables it, so the webview and plugin
// iframes never compete for a device (which used to surface as readonly).
func TestDesktopAudienceDisablesPresence(t *testing.T) {
	useTempConfig(t)
	useAudience(t, AudienceServer)

	cfg := defaultAccessConfig()
	cfg.Presence.Enabled = true
	if _, err := setAccessConfig(cfg); err != nil {
		t.Fatalf("save access config: %v", err)
	}

	SetAudience(AudienceServer)
	if !getAccessConfig().Presence.Enabled {
		t.Fatal("expected presence enabled for the standalone server")
	}

	SetAudience(AudienceDesktop)
	if getAccessConfig().Presence.Enabled {
		t.Fatal("expected presence disabled in the desktop app")
	}
	if !storedAccessConfig().Presence.Enabled {
		t.Fatal("expected the stored value to stay enabled for server mode")
	}
}

// Presence endpoints are no-ops in the desktop app: they report a free device
// instead of creating a session that could later block control.
func TestDesktopPresenceEndpointsAreNoOps(t *testing.T) {
	useTempConfig(t)
	useAudience(t, AudienceDesktop)
	preserveAllowRemoteAndroid(t)
	e := CreateEchoServerWithConfig(ServerConfig{DisablePluginAuth: true, Audience: AudienceDesktop})

	const deviceID = "a-desktop-presence-noop"

	req := httptest.NewRequest(http.MethodPut, "/api/v1/devices/"+deviceID+"/presence", nil)
	rec := httptest.NewRecorder()
	e.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("presence put failed: %d %s", rec.Code, rec.Body.String())
	}
	var body struct {
		Data Occupancy `json:"data"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatalf("decode occupancy: %v", err)
	}
	if body.Data.State != OccupancyFree {
		t.Fatalf("expected free occupancy, got %q", body.Data.State)
	}
	if body.Data.SessionID == "" || body.Data.Mode != AccessModeControl {
		t.Fatalf("desktop acquire must still issue a session: %+v", body.Data)
	}

	// The desktop snapshot stays empty (presence UI is disabled there).
	snapshot := httptest.NewRecorder()
	e.ServeHTTP(snapshot, httptest.NewRequest(http.MethodGet, "/api/v1/presence", nil))
	var snap struct {
		Data struct {
			Devices map[string]Occupancy `json:"devices"`
		} `json:"data"`
	}
	if err := json.Unmarshal(snapshot.Body.Bytes(), &snap); err != nil {
		t.Fatalf("decode snapshot: %v", err)
	}
	if _, exists := snap.Data.Devices[deviceID]; exists {
		t.Fatal("desktop snapshot must stay empty")
	}

	me := httptest.NewRecorder()
	e.ServeHTTP(me, httptest.NewRequest(http.MethodGet, "/api/v1/me", nil))
	var meBody struct {
		Data MeResponse `json:"data"`
	}
	if err := json.Unmarshal(me.Body.Bytes(), &meBody); err != nil {
		t.Fatalf("decode me: %v", err)
	}
	if meBody.Data.PresenceEnabled {
		t.Fatal("expected presence_enabled=false in the desktop app")
	}

	// The session exists in the manager so device requests can carry it.
	SetAudience(AudienceServer)
	snapshot = httptest.NewRecorder()
	e.ServeHTTP(snapshot, httptest.NewRequest(http.MethodGet, "/api/v1/presence", nil))
	if err := json.Unmarshal(snapshot.Body.Bytes(), &snap); err != nil {
		t.Fatalf("decode server snapshot: %v", err)
	}
	if _, exists := snap.Data.Devices[deviceID]; !exists {
		t.Fatal("desktop acquire must keep the unified session in the manager")
	}
	t.Cleanup(func() { presenceManagerInstance.ReleaseDevice(deviceID) })
}

// The multi-device page renews every device with the batch endpoint. On the
// desktop app that request must be a no-op instead of creating sessions.
func TestDesktopBatchPresenceIsNoOp(t *testing.T) {
	useTempConfig(t)
	useAudience(t, AudienceDesktop)
	preserveAllowRemoteAndroid(t)
	e := CreateEchoServerWithConfig(ServerConfig{DisablePluginAuth: true, Audience: AudienceDesktop})

	body := `{"devices":{"a-desktop-batch-1":{"mode":"control"},"a-desktop-batch-2":{"mode":"readonly"}}}`
	req := httptest.NewRequest(http.MethodPut, "/api/v1/presence", strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	e.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("batch presence failed: %d %s", rec.Code, rec.Body.String())
	}

	var res struct {
		Data struct {
			Devices map[string]Occupancy `json:"devices"`
		} `json:"data"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &res); err != nil {
		t.Fatalf("decode batch presence: %v", err)
	}
	if len(res.Data.Devices) != 2 {
		t.Fatalf("expected two devices in the response, got %d", len(res.Data.Devices))
	}
	for deviceID, occ := range res.Data.Devices {
		if occ.State != OccupancyFree || occ.SessionID == "" {
			t.Fatalf("expected free occupancy with session id for %s, got %+v", deviceID, occ)
		}
	}

	SetAudience(AudienceServer)
	snapshot := httptest.NewRecorder()
	e.ServeHTTP(snapshot, httptest.NewRequest(http.MethodGet, "/api/v1/presence", nil))
	var snap struct {
		Data struct {
			Devices map[string]Occupancy `json:"devices"`
		} `json:"data"`
	}
	if err := json.Unmarshal(snapshot.Body.Bytes(), &snap); err != nil {
		t.Fatalf("decode snapshot: %v", err)
	}
	for _, deviceID := range []string{"a-desktop-batch-1", "a-desktop-batch-2"} {
		if _, exists := snap.Data.Devices[deviceID]; !exists {
			t.Fatalf("desktop batch acquire must keep a session for %s", deviceID)
		}
	}
	t.Cleanup(func() {
		presenceManagerInstance.ReleaseDevice("a-desktop-batch-1")
		presenceManagerInstance.ReleaseDevice("a-desktop-batch-2")
	})
}

// The pagehide handler sends DELETE for every visited device. On the desktop
// app it must leave the shared manager alone.
func TestDesktopPresenceDeleteIsNoOp(t *testing.T) {
	useTempConfig(t)
	useAudience(t, AudienceDesktop)
	preserveAllowRemoteAndroid(t)

	const deviceID = "a-desktop-presence-delete"
	desktop := desktopIdentity()
	identity := testIdentity(desktop.ID, desktop.SessionID)
	SetAudience(AudienceServer)
	occ, perr := presenceManagerInstance.Acquire(deviceID, identity, AccessModeControl, false, "127.0.0.1", "ua")
	if perr != nil {
		t.Fatalf("seed presence session: %+v", perr)
	}
	SetAudience(AudienceDesktop)
	e := CreateEchoServerWithConfig(ServerConfig{DisablePluginAuth: true, Audience: AudienceDesktop})
	req := httptest.NewRequest(http.MethodDelete, "/api/v1/devices/"+deviceID+"/presence", nil)
	req.URL.Path = strings.Replace(req.URL.Path, deviceID, occ.SessionID, 1)
	rec := httptest.NewRecorder()
	e.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("desktop presence delete failed: %d %s", rec.Code, rec.Body.String())
	}
	if _, ok := presenceManagerInstance.Mode(deviceID, occ.SessionID); ok {
		t.Fatal("desktop session must be released by the explicit session delete")
	}
}

// Desktop HTTP requests and WebSocket handshakes (which carry different cookie
// state) still share the same identity, so device sessions are not rejected.
func TestDesktopIdentityIsStableAcrossRequests(t *testing.T) {
	useTempConfig(t)
	useAudience(t, AudienceDesktop)
	preserveAllowRemoteAndroid(t)
	e := CreateEchoServerWithConfig(ServerConfig{DisablePluginAuth: true, Audience: AudienceDesktop})

	const deviceID = "a-desktop-stable-identity"
	acquire := httptest.NewRequest(http.MethodPut, "/api/v1/devices/"+deviceID+"/presence", nil)
	acquire.Header.Set("User-Agent", "wails.io")
	rec := httptest.NewRecorder()
	e.ServeHTTP(rec, acquire)
	if rec.Code != http.StatusOK {
		t.Fatalf("acquire failed: %d %s", rec.Code, rec.Body.String())
	}
	var body struct {
		Data Occupancy `json:"data"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatalf("decode occupancy: %v", err)
	}
	if body.Data.SessionID == "" {
		t.Fatal("expected a session id")
	}
	t.Cleanup(func() { presenceManagerInstance.ReleaseDevice(deviceID) })

	// A request with a different User-Agent and a stale anonymous cookie must
	// still be recognized as the owner of the session.
	check := httptest.NewRequest(http.MethodGet, "/api/v1/devices/"+body.Data.SessionID+"/meta", nil)
	check.Header.Set("User-Agent", "other-agent")
	check.AddCookie(&http.Cookie{Name: sessionCookieName, Value: "stale-cookie-session-id"})
	checkRec := httptest.NewRecorder()
	e.ServeHTTP(checkRec, check)
	if checkRec.Code != http.StatusOK {
		t.Fatalf("session request rejected: %d %s", checkRec.Code, checkRec.Body.String())
	}
}

// The config endpoint reports the deployed audience so the UI can hide settings
// that only apply to the standalone server.
func TestConfigEndpointReportsAudience(t *testing.T) {
	useTempConfig(t)
	useAudience(t, AudienceDesktop)
	preserveAllowRemoteAndroid(t)
	e := CreateEchoServerWithConfig(ServerConfig{DisablePluginAuth: true, Audience: AudienceDesktop})

	rec := httptest.NewRecorder()
	e.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/v1/server/config", nil))
	var body struct {
		Data ServerConfig `json:"data"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatalf("decode config: %v", err)
	}
	if body.Data.Audience != AudienceDesktop {
		t.Fatalf("expected desktop audience, got %q", body.Data.Audience)
	}
}
