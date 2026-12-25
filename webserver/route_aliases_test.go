package webserver

import (
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestSettingsCanonicalRoutes(t *testing.T) {
	useTempConfig(t)
	e := CreateEchoServerWithConfig(ServerConfig{DisableDeviceListing: true})
	defer CloseCluster()
	t.Cleanup(func() { managementAuthDisabled = false })

	protected := []string{
		"/api/v1/settings/access",
		"/api/v1/settings/jev",
		"/api/v1/settings/myt",
		"/api/v1/settings/openai",
		"/api/v1/settings/market",
	}
	for _, path := range protected {
		for _, method := range []string{http.MethodGet, http.MethodPut} {
			rec := httptest.NewRecorder()
			e.ServeHTTP(rec, httptest.NewRequest(method, path, nil))
			if rec.Code != http.StatusUnauthorized {
				t.Errorf("%s %s: got %d, want %d", method, path, rec.Code, http.StatusUnauthorized)
			}
		}
	}

	for _, path := range []string{"/api/v1/server/config", "/api/v1/settings/locale"} {
		rec := httptest.NewRecorder()
		e.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, path, nil))
		if rec.Code != http.StatusOK {
			t.Errorf("GET %s: got %d, want %d", path, rec.Code, http.StatusOK)
		}
	}

	removed := []string{
		"/api/v1/config",
		"/api/v1/access/config",
		"/api/v1/jev/config",
		"/api/v1/myt/config",
		"/api/v1/openai/config",
		"/api/v1/market/source",
		"/api/v1/locale",
	}
	for _, path := range removed {
		rec := httptest.NewRecorder()
		e.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, path, nil))
		if rec.Code != http.StatusNotFound {
			t.Errorf("GET %s: got %d, want %d", path, rec.Code, http.StatusNotFound)
		}
	}
}

func TestSettingsCanonicalHandlers(t *testing.T) {
	useTempConfig(t)
	e := CreateEchoServerWithConfig(ServerConfig{DisableDeviceListing: true, DisablePluginAuth: true})
	defer CloseCluster()
	t.Cleanup(func() { managementAuthDisabled = false })

	for _, path := range []string{
		"/api/v1/server/config",
		"/api/v1/settings/access",
		"/api/v1/settings/jev",
		"/api/v1/settings/myt",
		"/api/v1/settings/openai",
		"/api/v1/settings/market",
		"/api/v1/settings/locale",
	} {
		rec := httptest.NewRecorder()
		e.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, path, nil))
		if rec.Code != http.StatusOK {
			t.Errorf("GET %s: got %d, want %d (%s)", path, rec.Code, http.StatusOK, rec.Body.String())
		}
	}
}

func TestRouteCompatibilityAliases(t *testing.T) {
	useTempConfig(t)
	e := CreateEchoServerWithConfig(ServerConfig{DisableDeviceListing: true})
	defer CloseCluster()

	registered := map[string]bool{}
	for _, route := range e.Routes() {
		registered[route.Method+" "+route.Path] = true
	}

	pairs := [][2]string{
		{"PATCH " + mePath, "PUT " + legacyMeNicknamePath},
		{"POST " + deviceActionPressKeyPath, "POST " + deviceActionPressKeyLegacyPath},
		{"POST " + deviceActionInputTextPath, "POST " + deviceActionInputTextLegacyPath},
		{"POST " + deviceActionClearTextPath, "POST " + deviceActionClearTextLegacyPath},
		{"POST " + deviceActionOpenURLPath, "POST " + deviceActionOpenURLLegacyPath},
		{"POST " + uiXPathQueryPath, "POST " + uiXPathQueryLegacyPath},
		{
			"PUT /api/v1/cluster/slaves/:slave_id/token",
			"POST /api/v1/cluster/slaves/:slave_id/rotate-token",
		},
	}
	for _, pair := range pairs {
		if !registered[pair[0]] {
			t.Errorf("canonical route %s is not registered", pair[0])
		}
		if !registered[pair[1]] {
			t.Errorf("compatibility alias %s is not registered", pair[1])
		}
	}

	if !registered["GET "+deviceUITreePath] {
		t.Errorf("canonical UITree route %s is not registered", deviceUITreePath)
	}
	if registered["GET /api/v1/devices/:device_id/ui/tree"] {
		t.Errorf("/api/v1/devices/:device_id/ui/tree must not be registered")
	}
}
