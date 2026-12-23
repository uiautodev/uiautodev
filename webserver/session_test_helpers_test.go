package webserver

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"github.com/labstack/echo/v4"
	"github.com/stretchr/testify/require"
)

// testAcquireSessionForRequest creates a session with the same identity
// credentials as req and returns its explicit session_id.
func testAcquireSessionForRequest(t *testing.T, e *echo.Echo, deviceID string, req *http.Request, mode string) string {
	t.Helper()
	if mode == "" {
		mode = "control"
	}
	body := `{"mode":"` + mode + `"}`
	probe := httptest.NewRequest(http.MethodPut, "/api/v1/devices/"+url.PathEscape(deviceID)+"/presence", strings.NewReader(body))
	probe.Header.Set("Content-Type", "application/json")
	for _, name := range []string{"Authorization", "User-Agent", "X-Uiautodev-Token"} {
		if v := req.Header.Get(name); v != "" {
			probe.Header.Set(name, v)
		}
	}
	for _, ck := range req.Cookies() {
		probe.AddCookie(ck)
	}
	probe.RemoteAddr = req.RemoteAddr
	rec := httptest.NewRecorder()
	e.ServeHTTP(rec, probe)
	require.Equal(t, http.StatusOK, rec.Code, "acquire test session: %s", rec.Body.String())
	var out struct {
		Data Occupancy `json:"data"`
	}
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &out))
	require.NotEmpty(t, out.Data.SessionID)
	return out.Data.SessionID
}

// attachTestSession acquires a session for the request identity and adds the
// X-Uiautodev-Session header.
func attachTestSession(t *testing.T, e *echo.Echo, deviceID string, req *http.Request, mode string) string {
	t.Helper()
	sid := testAcquireSessionForRequest(t, e, deviceID, req, mode)
	for _, prefix := range []string{"/api/v1/devices/", "/stream/devices/", "/proxy/devices/"} {
		old := prefix + url.PathEscape(deviceID) + "/"
		oldRaw := prefix + deviceID + "/"
		if strings.HasPrefix(req.URL.Path, old) {
			req.URL.Path = prefix + sid + "/" + strings.TrimPrefix(req.URL.Path, old)
		} else if strings.HasPrefix(req.URL.Path, oldRaw) {
			req.URL.Path = prefix + sid + "/" + strings.TrimPrefix(req.URL.Path, oldRaw)
		}
	}
	req.URL.RawPath = ""
	return sid
}
