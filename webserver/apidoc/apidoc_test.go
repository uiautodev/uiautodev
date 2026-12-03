package apidoc_test

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"

	"github.com/uiautodev/uiautodev/internal/apidocgen"
	"github.com/uiautodev/uiautodev/webserver"
	"github.com/uiautodev/uiautodev/webserver/apidoc"
)

type routeKey struct {
	method string
	path   string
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
		filepath.Join(root, "webserver", "apidoc", "spec.gen.go"): result.SpecGo,
		filepath.Join(root, "docs", "api.md"):                     result.Markdown,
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

	generated := make(map[routeKey]bool)
	for _, route := range apidoc.Generated() {
		generated[routeKey{route.Method, route.Path}] = true
	}

	live := make(map[routeKey]bool)
	for _, route := range e.Routes() {
		if !apidoc.InScope(route.Path) {
			continue
		}
		key := routeKey{route.Method, route.Path}
		live[key] = true
		if !generated[key] {
			t.Errorf("route %s %s is not in the generated spec; the generator reads direct e.METHOD/e.Group registrations in webserver, webserver/cluster and webserver/device, so check the registration form, document the handler, and run `go generate ./webserver`", route.Method, route.Path)
		}
	}
	for route := range generated {
		if !live[route] {
			t.Errorf("generated route %s %s is no longer registered; run `go generate ./webserver`", route.method, route.path)
		}
	}
}

func TestDocsHandlerReturnsGeneratedRoutes(t *testing.T) {
	e := webserver.CreateEchoServerWithConfig(webserver.ServerConfig{})
	defer webserver.CloseCluster()

	req := httptest.NewRequest(http.MethodGet, "/api/v1/docs", nil)
	rec := httptest.NewRecorder()
	e.ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("unexpected status %d: %s", rec.Code, rec.Body.String())
	}
	var body struct {
		Code int         `json:"code"`
		Data apidoc.Spec `json:"data"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if body.Code != 0 || len(body.Data.Routes) == 0 {
		t.Fatalf("unexpected body: %+v", body)
	}
	found := false
	foundNotes := false
	for _, route := range body.Data.Routes {
		if route.Summary == "" || route.Request == "" || route.Response == "" {
			t.Errorf("route %s %s is missing documentation", route.Method, route.Path)
		}
		if route.Notes != "" {
			foundNotes = true
		}
		if route.Method == http.MethodGet && route.Path == "/api/v1/docs" {
			found = true
		}
	}
	if !found {
		t.Error("docs endpoint does not list itself")
	}
	if !foundNotes {
		t.Error("handler notes after Response: are not exposed")
	}
}
