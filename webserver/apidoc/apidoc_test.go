package apidoc_test

import (
	"encoding/json"
	"fmt"
	"math"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/uiautodev/uiautodev/internal/apidocgen"
	"github.com/uiautodev/uiautodev/webserver"
	"github.com/uiautodev/uiautodev/webserver/apidoc"
)

const legacyOpenAPIPath = "/api/v1/openapi.json"

type openAPIDocument struct {
	OpenAPI    string                    `json:"openapi"`
	Paths      map[string]map[string]any `json:"paths"`
	Components struct {
		Schemas map[string]map[string]any `json:"schemas"`
	} `json:"components"`
}

func TestLegacyRoutesStayOutOfGeneratedSpec(t *testing.T) {
	document := loadDocument(t)
	legacy := []string{
		"/api/v1/openapi.json",
		"/api/v1/devices/{device_id}/actions/press_key",
		"/api/v1/devices/{device_id}/actions/input_text",
		"/api/v1/devices/{device_id}/actions/clear_text",
		"/api/v1/devices/{device_id}/actions/open_url",
		"/api/v1/ui/xpath_query",
		"/api/v1/me/nickname",
		"/api/v1/config",
		"/api/v1/access/config",
		"/api/v1/jev/config",
		"/api/v1/myt/config",
		"/api/v1/openai/config",
		"/api/v1/market/source",
		"/api/v1/locale",
	}
	for _, path := range legacy {
		if _, ok := document.Paths[path]; ok {
			t.Errorf("legacy route %s must stay out of the generated spec", path)
		}
	}
}

func TestGeneratedSpecMatchesCommittedFiles(t *testing.T) {
	root, err := apidocgen.FindRoot(".")
	if err != nil {
		t.Fatal(err)
	}
	result, err := apidocgen.Generate(root)
	if err != nil {
		t.Fatalf("generate: %v", err)
	}
	targets := map[string][]byte{
		filepath.Join(root, "webserver", "apidoc", "openapi.gen.json"): result.OpenAPI,
		filepath.Join(root, "docs", "api.md"):                          result.Markdown,
	}
	for path, want := range targets {
		got, err := os.ReadFile(path)
		if err != nil {
			t.Fatalf("read %s: %v", path, err)
		}
		if string(got) != string(want) {
			t.Errorf("%s is stale; run `go generate ./webserver`", path)
		}
	}
}

func TestGeneratedSpecCoversEchoRoutes(t *testing.T) {
	e := webserver.CreateEchoServerWithConfig(webserver.ServerConfig{})
	defer webserver.CloseCluster()

	document := loadDocument(t)
	generated := map[string]bool{}
	for path, item := range document.Paths {
		for method := range item {
			generated[strings.ToUpper(method)+" "+echoPath(path)] = true
		}
	}

	live := map[string]bool{}
	for _, route := range e.Routes() {
		if !strings.HasPrefix(route.Path, "/api/") &&
			!strings.HasPrefix(route.Path, "/stream/") &&
			route.Path != "/openapi.json" {
			continue
		}
		if route.Method+" "+route.Path == "GET "+legacyOpenAPIPath || apidocgen.IsRouteAlias(route.Method, route.Path) {
			continue
		}
		key := route.Method + " " + route.Path
		live[key] = true
		if !generated[key] {
			t.Errorf("route %s %s is not in the generated spec; document the handler and run `go generate ./webserver`", route.Method, route.Path)
		}
	}
	for route := range generated {
		if !live[route] {
			t.Errorf("generated route %s is no longer registered; run `go generate ./webserver`", route)
		}
	}
}

func TestOpenAPIHandlerReturnsDocument(t *testing.T) {
	e := webserver.CreateEchoServerWithConfig(webserver.ServerConfig{})
	defer webserver.CloseCluster()

	req := httptest.NewRequest(http.MethodGet, "/openapi.json", nil)
	rec := httptest.NewRecorder()
	e.ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("unexpected status %d: %s", rec.Code, rec.Body.String())
	}
	if contentType := rec.Header().Get("Content-Type"); !strings.HasPrefix(contentType, "application/json") {
		t.Fatalf("unexpected content type %q", contentType)
	}
	legacyReq := httptest.NewRequest(http.MethodGet, legacyOpenAPIPath, nil)
	legacyRec := httptest.NewRecorder()
	e.ServeHTTP(legacyRec, legacyReq)
	if legacyRec.Code != http.StatusMovedPermanently {
		t.Fatalf("legacy path returned %d, want %d", legacyRec.Code, http.StatusMovedPermanently)
	}
	if location := legacyRec.Header().Get("Location"); location != "/openapi.json" {
		t.Fatalf("legacy path redirects to %q, want /openapi.json", location)
	}
	var document openAPIDocument
	if err := json.Unmarshal(rec.Body.Bytes(), &document); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if document.OpenAPI != "3.1.0" {
		t.Fatalf("unexpected OpenAPI version %q", document.OpenAPI)
	}
	if _, ok := document.Paths[legacyOpenAPIPath]; ok {
		t.Fatalf("legacy alias %s must stay out of the generated document", legacyOpenAPIPath)
	}
	operation, ok := document.Paths["/openapi.json"]["get"]
	if !ok {
		t.Fatal("OpenAPI document does not list itself")
	}
	operationMap, _ := operation.(map[string]any)
	if operationMap["summary"] == nil || operationMap["responses"] == nil {
		t.Fatalf("openapi.json operation is incomplete: %+v", operation)
	}
	if len(document.Components.Schemas) == 0 {
		t.Fatal("OpenAPI document has no component schemas")
	}
	for name, schema := range document.Components.Schemas {
		if schema["type"] == nil && schema["$ref"] == nil && schema["oneOf"] == nil {
			t.Errorf("schema %s has no type", name)
		}
	}
}

// TestGeneratedExamplesMatchSchemaTypes walks the committed document and fails
// when an example contradicts its schema type, such as a number on a string
// property. Such a pair breaks OpenAPI validation and SDK generation, and it is
// easy to introduce with a struct tag comment.
func TestGeneratedExamplesMatchSchemaTypes(t *testing.T) {
	var document any
	if err := json.Unmarshal(apidoc.Spec(), &document); err != nil {
		t.Fatalf("decode embedded spec: %v", err)
	}
	var walk func(where string, value any)
	walk = func(where string, value any) {
		switch node := value.(type) {
		case map[string]any:
			if example, ok := node["example"]; ok {
				if typ, ok := node["type"].(string); ok && !exampleMatchesType(example, typ) {
					t.Errorf("%s: example %#v does not match type %q", where, example, typ)
				}
			}
			for key, child := range node {
				walk(where+"."+key, child)
			}
		case []any:
			for i, child := range node {
				walk(fmt.Sprintf("%s[%d]", where, i), child)
			}
		}
	}
	walk("document", document)
}

// exampleMatchesType reports whether example is a valid JSON value for the
// given OpenAPI type. Unknown or composite types (oneOf, $ref, any) are left to
// the schema itself.
func exampleMatchesType(example any, typ string) bool {
	switch typ {
	case "string":
		_, ok := example.(string)
		return ok
	case "boolean":
		_, ok := example.(bool)
		return ok
	case "integer":
		value, ok := example.(float64)
		return ok && value == math.Trunc(value)
	case "number":
		_, ok := example.(float64)
		return ok
	case "array":
		_, ok := example.([]any)
		return ok
	case "object":
		_, ok := example.(map[string]any)
		return ok
	default:
		return true
	}
}

func loadDocument(t *testing.T) openAPIDocument {
	t.Helper()
	var document openAPIDocument
	if err := json.Unmarshal(apidoc.Spec(), &document); err != nil {
		t.Fatalf("decode embedded spec: %v", err)
	}
	return document
}

// echoPath converts /api/v1/devices/{device_id} back to the Echo form
// /api/v1/devices/:device_id and a catch-all {path} back to * so the generated
// paths compare with e.Routes().
func echoPath(path string) string {
	segments := strings.Split(path, "/")
	for i, segment := range segments {
		if segment == "{path}" {
			segments[i] = "*"
			continue
		}
		if strings.HasPrefix(segment, "{") && strings.HasSuffix(segment, "}") {
			segments[i] = ":" + strings.TrimSuffix(strings.TrimPrefix(segment, "{"), "}")
		}
	}
	return strings.Join(segments, "/")
}
