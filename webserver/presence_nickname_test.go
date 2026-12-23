package webserver

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// TestPresenceUnnamedAnonymousCannotOccupy pins the rule that anonymous callers
// must pick a nickname before they can hold a control session: the presence
// API rejects them with 403, implicit device requests fall back to read-only
// observation, and takeover stays unavailable.
func TestPresenceUnnamedAnonymousCannotOccupy(t *testing.T) {
	useTempConfig(t)
	useSyntheticDevices(t)
	cfg := defaultAccessConfig()
	cfg.Presence.Takeover = TakeoverAll
	if _, err := setAccessConfig(cfg); err != nil {
		t.Fatalf("save config: %v", err)
	}
	e := CreateEchoServerWithConfig(ServerConfig{DisableDeviceListing: true})
	const deviceID = "a-unnamed"
	t.Cleanup(func() { presenceManagerInstance.ReleaseDevice(deviceID) })

	request := func(body string) *httptest.ResponseRecorder {
		t.Helper()
		req := httptest.NewRequest(http.MethodPut, "/api/v1/devices/"+deviceID+"/presence", strings.NewReader(body))
		req.RemoteAddr = "198.51.100.7:4321"
		req.Header.Set("User-Agent", "unnamed-browser")
		req.Header.Set("Content-Type", "application/json")
		rec := httptest.NewRecorder()
		e.ServeHTTP(rec, req)
		return rec
	}

	// Without the nickname cookie the explicit acquire is rejected outright.
	rejected := request(`{"mode":"control"}`)
	if rejected.Code != http.StatusForbidden {
		t.Fatalf("expected 403, got %d %s", rejected.Code, rejected.Body.String())
	}
	if _, ok := presenceManagerInstance.Snapshot(nil, "")[deviceID]; ok {
		t.Fatal("a rejected anonymous request must not occupy the device")
	}
	// Takeover is rejected the same way, whatever the takeover policy says.
	if rec := request(`{"mode":"control","takeover":true}`); rec.Code != http.StatusForbidden {
		t.Fatalf("expected 403 for anonymous takeover, got %d %s", rec.Code, rec.Body.String())
	}

	// With a nickname the same session can acquire control.
	namedReq := httptest.NewRequest(http.MethodPut, "/api/v1/devices/"+deviceID+"/presence", strings.NewReader(`{"mode":"control"}`))
	namedReq.RemoteAddr = "198.51.100.7:4321"
	namedReq.Header.Set("User-Agent", "unnamed-browser")
	namedReq.Header.Set("Content-Type", "application/json")
	namedReq.AddCookie(nicknameCookie("Alice"))
	named := httptest.NewRecorder()
	e.ServeHTTP(named, namedReq)
	if named.Code != http.StatusOK {
		t.Fatalf("named anonymous caller must acquire control, got %d %s", named.Code, named.Body.String())
	}
	if occ := decodeOccupancy(t, named); occ.State != OccupancyMine {
		t.Fatalf("expected mine after the nickname was set, got %s", occ.State)
	}
	presenceManagerInstance.ReleaseDevice(deviceID)

	// Renaming keeps the session: the second acquire must not be blocked.
	renamedReq := httptest.NewRequest(http.MethodPut, "/api/v1/devices/"+deviceID+"/presence", strings.NewReader(`{"mode":"control"}`))
	renamedReq.RemoteAddr = "198.51.100.7:4321"
	renamedReq.Header.Set("User-Agent", "unnamed-browser")
	renamedReq.Header.Set("Content-Type", "application/json")
	renamedReq.AddCookie(nicknameCookie("Bob"))
	renamed := httptest.NewRecorder()
	e.ServeHTTP(renamed, renamedReq)
	if renamed.Code != http.StatusOK {
		t.Fatalf("renamed anonymous caller must keep control, got %d %s", renamed.Code, renamed.Body.String())
	}
	var renamedBody struct {
		Data Occupancy `json:"data"`
	}
	if err := json.Unmarshal(renamed.Body.Bytes(), &renamedBody); err != nil {
		t.Fatalf("decode renamed occupancy: %v", err)
	}
	if len(renamedBody.Data.Occupants) != 1 || renamedBody.Data.Occupants[0].Nickname != "Bob" {
		t.Fatalf("expected the occupancy to show the new nickname, got %+v", renamedBody.Data.Occupants)
	}
}

// TestPresenceUnnamedAnonymousBatchControlRejected applies the same rule to the
// batch endpoint: one control entry is enough to reject the whole request.
func TestPresenceUnnamedAnonymousBatchControlRejected(t *testing.T) {
	useTempConfig(t)
	e := CreateEchoServerWithConfig(ServerConfig{DisableDeviceListing: true})

	req := httptest.NewRequest(http.MethodPut, "/api/v1/presence", strings.NewReader(`{"devices":{"d-demo":{"mode":"control"}}}`))
	req.RemoteAddr = "198.51.100.7:4321"
	req.Header.Set("User-Agent", "unnamed-batch")
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	e.ServeHTTP(rec, req)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("expected 403, got %d %s", rec.Code, rec.Body.String())
	}
	if _, ok := presenceManagerInstance.Snapshot(nil, "")["d-demo"]; ok {
		t.Fatal("a rejected batch must not occupy the device")
	}
}

// TestPresenceUnnamedAnonymousAutoObserves covers the implicit path: a device
// request from an unnamed anonymous browser creates a read-only session (when
// observers are allowed) instead of a control session. The demo platform keeps
// the real inventory check without touching adb.
func TestPresenceUnnamedAnonymousAutoObserves(t *testing.T) {
	useTempConfig(t)
	e := CreateEchoServerWithConfig(ServerConfig{DisableDeviceListing: true})
	const deviceID = "d-demo"
	t.Cleanup(func() { presenceManagerInstance.ReleaseDevice(deviceID) })

	req := httptest.NewRequest(http.MethodGet, "/api/v1/devices/"+deviceID+"/screenshot", nil)
	req.RemoteAddr = "198.51.100.7:4321"
	req.Header.Set("User-Agent", "unnamed-observer")
	rec := httptest.NewRecorder()
	e.ServeHTTP(rec, req)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("device request without session must be rejected, got %d %s", rec.Code, rec.Body.String())
	}
	// An unnamed anonymous caller may still acquire a read-only session.
	probe := httptest.NewRequest(http.MethodPut, "/api/v1/devices/"+deviceID+"/presence", strings.NewReader(`{"mode":"readonly"}`))
	probe.RemoteAddr = "198.51.100.7:4321"
	probe.Header.Set("User-Agent", "unnamed-observer")
	probe.Header.Set("Content-Type", "application/json")
	rec = httptest.NewRecorder()
	e.ServeHTTP(rec, probe)
	if rec.Code != http.StatusOK {
		t.Fatalf("readonly session should succeed for an unnamed observer, got %d %s", rec.Code, rec.Body.String())
	}
	var out struct {
		Data Occupancy `json:"data"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
		t.Fatal(err)
	}
	snapshot := presenceManagerInstance.Snapshot(nil, "")
	occ, exists := snapshot[deviceID]
	if !exists || len(occ.Observers) != 1 || occ.InUse || occ.Observers[0].Anonymous != true {
		t.Fatalf("expected a read-only session for the unnamed caller, got %+v", occ)
	}
	if occ.Observers[0].Nickname != "" {
		t.Fatalf("the unnamed observer must carry no nickname, got %+v", occ.Observers[0])
	}
}

// TestPresenceUnnamedAnonymousCannotTakeOverOrBeListed pins the takeover side:
// an unnamed caller can never be offered takeover, and its occupant record is
// still visible to others while it observes.
func TestPresenceUnnamedAnonymousCannotTakeOverOrBeListed(t *testing.T) {
	manager := newTestPresenceManager(t)
	cfg := defaultAccessConfig()
	cfg.Presence.Takeover = TakeoverAll
	if _, err := setAccessConfig(cfg); err != nil {
		t.Fatalf("save config: %v", err)
	}

	owner := testIdentity("anon:owner", "sess-owner")
	if _, perr := manager.Acquire("a-1", owner, AccessModeControl, false, "ip", "ua"); perr != nil {
		t.Fatalf("owner acquire failed: %+v", perr)
	}

	unnamed := unnamedIdentity("anon:unnamed", "sess-unnamed")
	occ, perr := manager.Acquire("a-1", unnamed, AccessModeControl, true, "ip", "ua")
	if perr == nil || perr.Code != "nickname_required" {
		t.Fatalf("expected nickname_required, got %+v", perr)
	}
	if occ.CanTakeover {
		t.Fatalf("an unnamed anonymous caller must never be offered takeover")
	}

	// Observation still works and the occupant list keeps the visitor visible.
	obs, perr := manager.Acquire("a-1", unnamed, AccessModeReadOnly, false, "ip", "ua")
	if perr != nil {
		t.Fatalf("observe failed: %+v", perr)
	}
	if obs.State != OccupancyReadOnly {
		t.Fatalf("expected readonly, got %s", obs.State)
	}
	snapshot := manager.Occupancy("a-1", &owner.Identity, owner.SessionID)
	if len(snapshot.Observers) != 1 || snapshot.Observers[0].Name != "Anonymous" {
		t.Fatalf("expected the unnamed observer to be listed, got %+v", snapshot.Observers)
	}
}

// TestOccupancyJSONOmitsEmptyNickname makes sure the nickname field stays out
// of the wire format for callers that never chose one.
func TestOccupancyJSONOmitsEmptyNickname(t *testing.T) {
	manager := newTestPresenceManager(t)
	unnamed := unnamedIdentity("anon:unnamed", "sess-unnamed")
	if _, perr := manager.Acquire("a-1", unnamed, AccessModeReadOnly, false, "ip", "ua"); perr != nil {
		t.Fatalf("observe failed: %+v", perr)
	}
	occ := manager.Occupancy("a-1", &unnamed.Identity, unnamed.SessionID)
	if len(occ.Observers) != 1 {
		t.Fatalf("expected the observer to be listed, got %+v", occ.Observers)
	}
	data, err := json.Marshal(occ.Observers[0])
	if err != nil {
		t.Fatalf("marshal occupant: %v", err)
	}
	if strings.Contains(string(data), "nickname") {
		t.Fatalf("empty nickname must be omitted, got %s", data)
	}
}
