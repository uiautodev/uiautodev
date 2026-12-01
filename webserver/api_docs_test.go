package webserver

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/labstack/echo/v4"
)

// buildDocsTestServer returns a server with every default route registered and
// management auth disabled so no test needs a password.
func buildDocsTestServer(t *testing.T) *echo.Echo {
	t.Helper()
	return CreateEchoServerWithConfig(ServerConfig{DisablePluginAuth: true})
}

// registeredDocKeys mirrors buildDocsCatalog's grouping so the test can assert
// that no registered route is missing from the documentation.
func registeredDocKeys(e *echo.Echo) map[string]bool {
	routesByPath := map[string]map[string]bool{}
	for _, route := range e.Routes() {
		if route.Path == "/*" {
			continue
		}
		switch route.Method {
		case http.MethodHead, http.MethodOptions, http.MethodTrace, http.MethodConnect:
			continue
		}
		path := normalizeDocPath(route.Path)
		methods, ok := routesByPath[path]
		if !ok {
			methods = map[string]bool{}
			routesByPath[path] = methods
		}
		methods[route.Method] = true
	}

	keys := map[string]bool{}
	for path, methods := range routesByPath {
		isAny := true
		for _, method := range anyRouteMethods {
			if !methods[method] {
				isAny = false
				break
			}
		}
		if isAny {
			keys[docKey("ANY", path)] = true
			continue
		}
		for method := range methods {
			keys[docKey(method, path)] = true
		}
	}
	return keys
}

func TestAPIDocsCoverEveryRegisteredRoute(t *testing.T) {
	e := buildDocsTestServer(t)
	catalog := buildDocsCatalog(e)

	documented := make(map[string]bool, len(catalog.Endpoints))
	for _, endpoint := range catalog.Endpoints {
		documented[docKey(endpoint.Method, endpoint.Path)] = true
	}
	for key := range registeredDocKeys(e) {
		if !documented[key] {
			t.Errorf("route %s is registered but missing from /api/v1/docs", key)
		}
	}
}

func TestAPIDocsMetadataHasNoStaleEntries(t *testing.T) {
	e := buildDocsTestServer(t)
	registered := registeredDocKeys(e)

	seen := map[string]bool{}
	for _, endpoint := range apiEndpointDocs {
		key := docKey(endpoint.Method, normalizeDocPath(endpoint.Path))
		if seen[key] {
			t.Errorf("duplicate documentation entry for %s", key)
		}
		seen[key] = true
		if !registered[key] {
			t.Errorf("documentation entry %s does not match any registered route", key)
		}
	}
	for key := range registered {
		if _, ok := seen[key]; !ok {
			t.Errorf("route %s has no metadata; add it to apiEndpointDocs", key)
		}
	}
}

func TestAPIDocsMetadataIsValid(t *testing.T) {
	if len(DocTagList) != len(docTags) {
		t.Fatalf("DocTagList has %d tags but docTags has %d", len(DocTagList), len(docTags))
	}
	for i, tag := range DocTagList {
		if docTags[i].Key != tag {
			t.Errorf("docTags[%d] is %q, want %q", i, docTags[i].Key, tag)
		}
		if docTags[i].Description == "" {
			t.Errorf("tag %q has no description", tag)
		}
	}
	for _, endpoint := range apiEndpointDocs {
		key := docKey(endpoint.Method, normalizeDocPath(endpoint.Path))
		if endpoint.Summary == "" {
			t.Errorf("%s: summary is required", key)
		}
		if !endpoint.Tag.Valid() {
			t.Errorf("%s: invalid tag %q", key, endpoint.Tag)
		}
		if !endpoint.Auth.Valid() {
			t.Errorf("%s: invalid auth %q", key, endpoint.Auth)
		}
		if !endpoint.Transport.Valid() {
			t.Errorf("%s: invalid transport %q", key, endpoint.Transport)
		}
		if len(endpoint.Responses) == 0 {
			t.Errorf("%s: at least one response is required", key)
		}
		for _, param := range endpoint.Params {
			if param.Name == "" || !param.In.Valid() || !param.Type.Valid() {
				t.Errorf("%s: invalid parameter %+v", key, param)
			}
		}
		if endpoint.Body != nil {
			if endpoint.Body.ContentType == "" {
				t.Errorf("%s: body content type is required", key)
			}
			for _, field := range endpoint.Body.Fields {
				if field.Name == "" || !field.Type.Valid() {
					t.Errorf("%s: invalid body field %+v", key, field)
				}
			}
		}
	}
}

func TestAPIDocsEndpoint(t *testing.T) {
	e := buildDocsTestServer(t)
	req := httptest.NewRequest(http.MethodGet, "/api/v1/docs", nil)
	rec := httptest.NewRecorder()
	e.ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("unexpected status %d: %s", rec.Code, rec.Body.String())
	}
	var envelope struct {
		Code int        `json:"code"`
		Data DocCatalog `json:"data"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &envelope); err != nil {
		t.Fatalf("decode failed: %v", err)
	}
	if envelope.Code != 0 {
		t.Fatalf("unexpected envelope code %d", envelope.Code)
	}
	if len(envelope.Data.Endpoints) < 50 {
		t.Fatalf("expected a full catalog, got %d endpoints", len(envelope.Data.Endpoints))
	}
	if len(envelope.Data.Tags) == 0 {
		t.Fatal("expected documentation tags")
	}

	found := false
	for _, endpoint := range envelope.Data.Endpoints {
		if endpoint.Method == http.MethodGet && endpoint.Path == "/api/v1/devices/{device_id}/screenshot" {
			found = true
			break
		}
	}
	if !found {
		t.Fatal("expected the device screenshot endpoint in the catalog")
	}
}

func TestOpenAPISpecEndpoint(t *testing.T) {
	e := buildDocsTestServer(t)
	req := httptest.NewRequest(http.MethodGet, "/api/v1/docs/openapi.json", nil)
	rec := httptest.NewRecorder()
	e.ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("unexpected status %d: %s", rec.Code, rec.Body.String())
	}
	var spec struct {
		OpenAPI string         `json:"openapi"`
		Paths   map[string]any `json:"paths"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &spec); err != nil {
		t.Fatalf("decode failed: %v", err)
	}
	if spec.OpenAPI != "3.1.0" {
		t.Fatalf("unexpected openapi version %q", spec.OpenAPI)
	}
	for _, path := range []string{
		"/api/v1/devices",
		"/api/v1/devices/{device_id}/actions/tap",
		"/api/v1/docs/openapi.json",
	} {
		if _, ok := spec.Paths[path]; !ok {
			t.Errorf("expected %s in the OpenAPI paths", path)
		}
	}
}
