package webserver

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/labstack/echo/v4"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/uiautodev/uiautodev/webserver/device"
)

const sharedTestDeviceID = "d-share-test"

// sharedSessionServerParts starts a server with one synthetic demo device and
// two API tokens: an admin owner and a regular guest.
func sharedSessionServerParts(t *testing.T) (*echo.Echo, string, string) {
	t.Helper()
	useTempConfig(t)
	useSyntheticDevices(t)

	owner, err := createAPIToken("share-owner", TokenRoleAdmin)
	require.NoError(t, err)
	guest, err := createAPIToken("share-guest", TokenRoleUser)
	require.NoError(t, err)

	presenceManagerInstance.ReleaseDevice(sharedTestDeviceID)
	deviceManagerInstance.ReleaseDevice(sharedTestDeviceID)
	e := CreateEchoServerWithConfig(ServerConfig{DisableDeviceListing: true})
	device.RegisterRemoteDeviceResolver(func(id string) (device.Device, bool) {
		if id != sharedTestDeviceID {
			return nil, false
		}
		return device.NewDemoDevice(sharedTestDeviceID), true
	})
	t.Cleanup(func() {
		device.RegisterRemoteDeviceResolver(nil)
		presenceManagerInstance.ReleaseDevice(sharedTestDeviceID)
		deviceManagerInstance.ReleaseDevice(sharedTestDeviceID)
	})
	return e, owner.Token, guest.Token
}

// acquireTestSession acquires a session for token and returns its ID.
func acquireTestSession(t *testing.T, e *echo.Echo, token, mode string) string {
	t.Helper()
	req := httptest.NewRequest(http.MethodPut, "/api/v1/devices/"+sharedTestDeviceID+"/presence",
		strings.NewReader(`{"mode":"`+mode+`"}`))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+token)
	rec := httptest.NewRecorder()
	e.ServeHTTP(rec, req)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	sessionID := decodeOccupancy(t, rec).SessionID
	require.NotEmpty(t, sessionID)
	return sessionID
}

// sharedSessionServer starts a server with an owner control session.
func sharedSessionServer(t *testing.T) (*echo.Echo, string, string, string) {
	t.Helper()
	e, ownerToken, guestToken := sharedSessionServerParts(t)
	sessionID := acquireTestSession(t, e, ownerToken, "control")
	return e, sessionID, ownerToken, guestToken
}

// messageOf returns the envelope message of an API response.
func messageOf(t *testing.T, body []byte) string {
	t.Helper()
	var out struct {
		Message string `json:"message"`
	}
	require.NoError(t, json.Unmarshal(body, &out))
	return out.Message
}

func TestSharedSessionLinkAllowsGuestControl(t *testing.T) {
	e, sessionID, _, guestToken := sharedSessionServer(t)

	window := httptest.NewRequest(http.MethodGet, "/api/v1/devices/"+sessionID+"/window/size", nil)
	window.Header.Set("Authorization", "Bearer "+guestToken)
	rec := httptest.NewRecorder()
	e.ServeHTTP(rec, window)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())

	// The guest uses the session with the applicant's control permission.
	tap := httptest.NewRequest(http.MethodPost, "/api/v1/devices/"+sessionID+"/actions/tap",
		strings.NewReader(`{"x":1,"y":2}`))
	tap.Header.Set("Content-Type", "application/json")
	tap.Header.Set("Authorization", "Bearer "+guestToken)
	rec = httptest.NewRecorder()
	e.ServeHTTP(rec, tap)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
}

func TestSharedSessionLinkWorksForAnonymousViewer(t *testing.T) {
	e, sessionID, _, _ := sharedSessionServer(t)

	req := httptest.NewRequest(http.MethodGet, "/api/v1/devices/"+sessionID+"/window/size", nil)
	req.Header.Set("User-Agent", "shared-anonymous-viewer")
	rec := httptest.NewRecorder()
	e.ServeHTTP(rec, req)
	require.Equal(t, http.StatusOK, rec.Code, "an anonymous viewer without a nickname must join the link: %s", rec.Body.String())
}

func TestSharedSessionViewerCannotMutateOrRelease(t *testing.T) {
	e, sessionID, ownerToken, guestToken := sharedSessionServer(t)

	// A viewer may renew the session, but not change its mode.
	change := httptest.NewRequest(http.MethodPut, "/api/v1/devices/"+sessionID+"/presence",
		strings.NewReader(`{"mode":"readonly"}`))
	change.Header.Set("Content-Type", "application/json")
	change.Header.Set("Authorization", "Bearer "+guestToken)
	rec := httptest.NewRecorder()
	e.ServeHTTP(rec, change)
	assert.Equal(t, http.StatusForbidden, rec.Code, rec.Body.String())
	assert.Equal(t, "session_not_owner", messageOf(t, rec.Body.Bytes()))
	var denied struct {
		Data Occupancy `json:"data"`
	}
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &denied))
	assert.Equal(t, AccessModeControl, denied.Data.Mode, "the denial still carries the real occupancy")
	assert.True(t, denied.Data.Mine, "the window is a viewer, not an empty occupancy")

	heartbeat := httptest.NewRequest(http.MethodPut, "/api/v1/devices/"+sessionID+"/presence",
		strings.NewReader(`{}`))
	heartbeat.Header.Set("Content-Type", "application/json")
	heartbeat.Header.Set("Authorization", "Bearer "+guestToken)
	rec = httptest.NewRecorder()
	e.ServeHTTP(rec, heartbeat)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	guestOcc := decodeOccupancy(t, rec)
	assert.Equal(t, sessionID, guestOcc.SessionID, "a heartbeat must not create a second session")
	assert.True(t, guestOcc.Shared, "a viewer's occupancy is marked shared")

	// Leaving the shared link must not end the applicant's session.
	leave := httptest.NewRequest(http.MethodDelete, "/api/v1/devices/"+sessionID+"/presence", nil)
	leave.Header.Set("Authorization", "Bearer "+guestToken)
	rec = httptest.NewRecorder()
	e.ServeHTTP(rec, leave)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())

	// DELETE /connect only drops the caller's forward endpoint; the applicant's
	// session carries on.
	release := httptest.NewRequest(http.MethodDelete, "/api/v1/devices/"+sessionID+"/connect", nil)
	release.Header.Set("Authorization", "Bearer "+guestToken)
	rec = httptest.NewRecorder()
	e.ServeHTTP(rec, release)
	assert.Equal(t, http.StatusOK, rec.Code, rec.Body.String())

	window := httptest.NewRequest(http.MethodGet, "/api/v1/devices/"+sessionID+"/window/size", nil)
	window.Header.Set("Authorization", "Bearer "+ownerToken)
	rec = httptest.NewRecorder()
	e.ServeHTTP(rec, window)
	require.Equal(t, http.StatusOK, rec.Code, "the owner session must survive a viewer leaving")

	// The owner can still end the session afterwards.
	end := httptest.NewRequest(http.MethodDelete, "/api/v1/devices/"+sessionID+"/presence", nil)
	end.Header.Set("Authorization", "Bearer "+ownerToken)
	rec = httptest.NewRecorder()
	e.ServeHTTP(rec, end)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	_, perr := presenceManagerInstance.ResolveSession(sessionID, sharedTestDeviceID)
	require.NotNil(t, perr)
	assert.Equal(t, "session_ended", perr.Code)
}

func TestSharedSessionEventsAllowOtherViewers(t *testing.T) {
	_, sessionID, ownerToken, _ := sharedSessionServer(t)
	ownerID := tokenIdentityID(t, ownerToken)

	viewer := Identity{ID: "token:someone-else", Name: "Viewer"}
	initial, detach, isViewer := presenceManagerInstance.SubscribeSession(sessionID, viewer, func(SessionEvent) {})
	require.NotNil(t, detach)
	defer detach()
	assert.True(t, isViewer)
	assert.Equal(t, "session", initial.Type)
	assert.Equal(t, sessionID, initial.SessionID)
	require.NotNil(t, initial.Occupancy)
	assert.Equal(t, OccupancyMine, initial.Occupancy.State)
	assert.True(t, initial.Occupancy.Shared, "a viewer's event stream is marked shared")

	ownerIdentity := Identity{ID: ownerID, Name: "owner"}
	ownerInitial, ownerDetach, isOwnerViewer := presenceManagerInstance.SubscribeSession(sessionID, ownerIdentity, func(SessionEvent) {})
	require.NotNil(t, ownerDetach)
	defer ownerDetach()
	assert.False(t, isOwnerViewer)
	assert.False(t, ownerInitial.Occupancy.Shared, "the applicant does not see a shared marker")
}

// TestSharedSessionViewersVisibleToOwner covers the applicant's device page:
// a shared-link viewer shows up in the session occupancy and the applicant's
// event stream gets a session_updated carrying that viewer list.
func TestSharedSessionViewersVisibleToOwner(t *testing.T) {
	_, sessionID, ownerToken, _ := sharedSessionServer(t)
	ownerID := tokenIdentityID(t, ownerToken)

	events := make(chan SessionEvent, 8)
	ownerIdentity := Identity{ID: ownerID, Name: "owner"}
	_, ownerDetach, _ := presenceManagerInstance.SubscribeSession(sessionID, ownerIdentity, func(ev SessionEvent) {
		events <- ev
	})
	defer ownerDetach()

	viewer := Identity{ID: "anon:shared-viewer", Name: "Shared Viewer", Nickname: "Shared Viewer"}
	_, viewerDetach, isViewer := presenceManagerInstance.SubscribeSession(sessionID, viewer, func(SessionEvent) {})
	require.True(t, isViewer)
	// The session-events handler announces the join; do it here because the
	// manager-level test bypasses the HTTP websocket.
	presenceManagerInstance.announceSessionViewers(sessionID)

	occ, ok := presenceManagerInstance.SessionOccupancy(sessionID, ownerID)
	require.True(t, ok)
	require.Len(t, occ.SharedViewers, 1)
	assert.Equal(t, "anon:shared-viewer", occ.SharedViewers[0].ID)
	assert.Equal(t, "Shared Viewer", occ.SharedViewers[0].Nickname)
	assert.False(t, occ.Shared, "the applicant sees its own view")

	var updated *SessionEvent
	require.Eventually(t, func() bool {
		for {
			select {
			case ev := <-events:
				if ev.Type == "session_updated" && ev.Occupancy != nil && len(ev.Occupancy.SharedViewers) == 1 {
					updated = &ev
					return true
				}
			default:
				return false
			}
		}
	}, time.Second, 10*time.Millisecond)
	require.NotNil(t, updated.Occupancy)
	assert.False(t, updated.Occupancy.Shared)
	assert.Equal(t, "anon:shared-viewer", updated.Occupancy.SharedViewers[0].ID)

	viewerDetach()
	require.Eventually(t, func() bool {
		current, ok := presenceManagerInstance.SessionOccupancy(sessionID, ownerID)
		return ok && len(current.SharedViewers) == 0
	}, time.Second, 10*time.Millisecond)
}

// tokenIdentityID resolves the presence identity of a bearer token.
func tokenIdentityID(t *testing.T, token string) string {
	t.Helper()
	record, ok, err := findAPIToken(token)
	require.NoError(t, err)
	require.True(t, ok)
	return "token:" + record.ID
}

func TestSharedSessionReadonlyShareBlocksControl(t *testing.T) {
	e, ownerToken, _ := sharedSessionServerParts(t)
	sessionID := acquireTestSession(t, e, ownerToken, "readonly")

	tap := httptest.NewRequest(http.MethodPost, "/api/v1/devices/"+sessionID+"/actions/tap",
		strings.NewReader(`{"x":1,"y":2}`))
	tap.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	e.ServeHTTP(rec, tap)
	assert.Equal(t, http.StatusForbidden, rec.Code, "a readonly share must not allow control")
	assert.Equal(t, "readonly", messageOf(t, rec.Body.Bytes()))

	// A readonly session cannot open or release a forwarding endpoint.
	release := httptest.NewRequest(http.MethodDelete, "/api/v1/devices/"+sessionID+"/connect", nil)
	rec = httptest.NewRecorder()
	e.ServeHTTP(rec, release)
	assert.Equal(t, http.StatusForbidden, rec.Code, "readonly sessions stay out of the debug endpoint")
}

func TestSharedSessionEndedLinkReportsEnded(t *testing.T) {
	e, sessionID, ownerToken, guestToken := sharedSessionServer(t)

	end := httptest.NewRequest(http.MethodDelete, "/api/v1/devices/"+sessionID+"/presence", nil)
	end.Header.Set("Authorization", "Bearer "+ownerToken)
	rec := httptest.NewRecorder()
	e.ServeHTTP(rec, end)
	require.Equal(t, http.StatusOK, rec.Code)

	change := httptest.NewRequest(http.MethodPut, "/api/v1/devices/"+sessionID+"/presence",
		strings.NewReader(`{"mode":"control"}`))
	change.Header.Set("Content-Type", "application/json")
	change.Header.Set("Authorization", "Bearer "+guestToken)
	rec = httptest.NewRecorder()
	e.ServeHTTP(rec, change)
	assert.Equal(t, http.StatusGone, rec.Code, "an ended link must report the end, not an ownership denial")
	assert.Equal(t, "session_ended", messageOf(t, rec.Body.Bytes()))
}

// TestDeleteConnectReleasesOnlyCallerPort locks the contract of
// DELETE /api/v1/devices/{id}/connect: it closes the caller's forwarding
// endpoint and nothing else. Other users' endpoints and the presence sessions
// survive.
func TestDeleteConnectReleasesOnlyCallerPort(t *testing.T) {
	useTempConfig(t)
	useSyntheticDevices(t)
	owner, err := createAPIToken("port-owner", TokenRoleAdmin)
	require.NoError(t, err)
	guest, err := createAPIToken("port-guest", TokenRoleUser)
	require.NoError(t, err)
	e := CreateEchoServerWithConfig(ServerConfig{DisableDeviceListing: true})

	ports := map[string]*[]*stubConnectDevice{
		"d-port-a": {},
		"d-port-b": {},
	}
	nextPort := 43000
	device.RegisterRemoteDeviceResolver(func(id string) (device.Device, bool) {
		list, ok := ports[id]
		if !ok {
			return nil, false
		}
		d := &stubConnectDevice{port: nextPort}
		nextPort++
		*list = append(*list, d)
		return d, true
	})
	t.Cleanup(func() {
		device.RegisterRemoteDeviceResolver(nil)
		for id := range ports {
			presenceManagerInstance.ReleaseDevice(id)
			deviceManagerInstance.ReleaseDevice(id)
		}
	})

	open := func(token, deviceID string) (sessionID string, endpoint string) {
		t.Helper()
		acquire := httptest.NewRequest(http.MethodPut, "/api/v1/devices/"+deviceID+"/presence",
			strings.NewReader(`{"mode":"control"}`))
		acquire.Header.Set("Content-Type", "application/json")
		acquire.Header.Set("Authorization", "Bearer "+token)
		rec := httptest.NewRecorder()
		e.ServeHTTP(rec, acquire)
		require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
		sid := decodeOccupancy(t, rec).SessionID

		connect := httptest.NewRequest(http.MethodGet, "/api/v1/devices/"+sid+"/connect", nil)
		connect.Header.Set("Authorization", "Bearer "+token)
		rec = httptest.NewRecorder()
		e.ServeHTTP(rec, connect)
		require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
		var out struct {
			Data device.DeviceConnectInfo `json:"data"`
		}
		require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &out))
		require.NotEmpty(t, out.Data.Endpoint)
		return sid, out.Data.Endpoint
	}

	ownerSession, _ := open(owner.Token, "d-port-a")
	_, _ = open(guest.Token, "d-port-b")
	require.Len(t, *ports["d-port-a"], 1)
	require.Len(t, *ports["d-port-b"], 1)

	release := httptest.NewRequest(http.MethodDelete, "/api/v1/devices/"+ownerSession+"/connect", nil)
	release.Header.Set("Authorization", "Bearer "+owner.Token)
	rec := httptest.NewRecorder()
	e.ServeHTTP(rec, release)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())

	assert.True(t, (*ports["d-port-a"])[0].released, "the caller's endpoint is released")
	assert.False(t, (*ports["d-port-b"])[0].released, "another user's endpoint stays open")

	mode, perr := presenceManagerInstance.ResolveSession(ownerSession, "d-port-a")
	require.Nil(t, perr, "releasing the endpoint must not end the session")
	assert.Equal(t, AccessModeControl, mode)
}
