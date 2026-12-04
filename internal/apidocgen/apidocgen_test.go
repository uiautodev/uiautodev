package apidocgen

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// TestGenerateHandlesGroupsAndNotes pins the two parsing rules that are easy to
// lose: routes mounted on an Echo group carry its prefix, and paragraphs after
// Response: become notes instead of being discarded.
func TestGenerateHandlesGroupsAndNotes(t *testing.T) {
	root := t.TempDir()
	files := map[string]string{
		"webserver/server.go": `package webserver

const apiPrefix = "/api/v1"

type Device struct {
	ID string
}

// Lists devices.
//
// Request: none
// Response: APIResponse<[]Device>
func listHandler(c any) {}

// Returns a device.
//
// Request: none
// Response: APIResponse<Device>
//
// An empty id is rejected before touching the device.
func deviceHandler(c any) {}

func register(e any) {
	api := e.Group(apiPrefix)
	api.GET("/devices", listHandler)
	devices := api.Group("/devices")
	devices.GET("/:device_id", deviceHandler)
}
`,
		"webserver/cluster/master.go": "package cluster\n",
		"webserver/device/device.go":  "package device\n",
		"webserver/apidoc/apidoc.go":  "package apidoc\n",
		"internal/update/update.go":   "package update\n",
	}
	for name, content := range files {
		path := filepath.Join(root, name)
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}

	result, err := Generate(root)
	if err != nil {
		t.Fatalf("generate: %v", err)
	}
	if len(result.Routes) != 2 {
		t.Fatalf("expected 2 routes, got %+v", result.Routes)
	}
	routes := map[string]string{}
	for _, route := range result.Routes {
		routes[route.Method+" "+route.Path] = route.Notes
	}
	if _, ok := routes["GET /api/v1/devices"]; !ok {
		t.Errorf("group prefix was not applied: %+v", result.Routes)
	}
	notes, ok := routes["GET /api/v1/devices/:device_id"]
	if !ok {
		t.Fatalf("nested group route missing: %+v", result.Routes)
	}
	if notes != "An empty id is rejected before touching the device." {
		t.Errorf("unexpected notes %q", notes)
	}
	openapi := string(result.OpenAPI)
	if !strings.Contains(openapi, `"type": "array"`) ||
		!strings.Contains(openapi, `"$ref": "#/components/schemas/Device"`) {
		t.Errorf("[]Device did not resolve to an array of component refs:\n%s", openapi)
	}
}

// TestParseValueGoSlices keeps the Go slice syntax []T (including nested
// slices and package-qualified element types) from collapsing into `any`.
func TestHTTPStatusServiceUnavailable(t *testing.T) {
	if got := httpStatusCodes["StatusServiceUnavailable"]; got != 503 {
		t.Fatalf("StatusServiceUnavailable mapped to %d, want 503", got)
	}
	if got := statusDescription(503); got != "Service Unavailable" {
		t.Fatalf("503 description = %q", got)
	}
}

func TestParseValueGoSlices(t *testing.T) {
	tests := []struct {
		raw        string
		elemKind   schemaKind
		elemRef    typeRef
		elemString string
	}{
		{raw: "[]APIDevice", elemKind: exprRef, elemRef: typeRef{name: "APIDevice"}},
		{raw: "[]string", elemKind: exprPrimitive, elemString: "string"},
		{raw: "[]device.Screen", elemKind: exprRef, elemRef: typeRef{pkg: "device", name: "Screen"}},
		{raw: "[][]APIDevice", elemKind: exprArray},
	}
	for _, tt := range tests {
		expr := parseValue(tt.raw)
		if expr.kind != exprArray {
			t.Fatalf("parseValue(%q) = %+v, want an array", tt.raw, expr)
		}
		elem := expr.elem
		if elem == nil || elem.kind != tt.elemKind {
			t.Fatalf("parseValue(%q) element = %+v, want kind %v", tt.raw, elem, tt.elemKind)
		}
		switch tt.elemKind {
		case exprRef:
			if elem.ref != tt.elemRef {
				t.Errorf("parseValue(%q) element ref = %+v, want %+v", tt.raw, elem.ref, tt.elemRef)
			}
		case exprPrimitive:
			if elem.primitive != tt.elemString {
				t.Errorf("parseValue(%q) element primitive = %q, want %q", tt.raw, elem.primitive, tt.elemString)
			}
		}
	}
}

// TestParseDocKeepsContinuationLines pins the rule that the second line of a
// multi-line Request: is appended to the request instead of silently
// disappearing, while a blank line after Response: starts the notes.
func TestParseDocKeepsContinuationLines(t *testing.T) {
	summary, request, response, notes, params, _, err := parseDoc([]string{
		"Creates a session.",
		"",
		"Request: JSON {",
		`  "mode": "control",`,
		"}",
		"Params: query device_id: string",
		"  and a second parameter line",
		"Response: APIResponse<Occupancy>",
		"",
		"An empty mode defaults to control.",
	})
	if err != nil {
		t.Fatalf("parseDoc: %v", err)
	}
	if summary != "Creates a session." {
		t.Errorf("summary = %q", summary)
	}
	if !strings.Contains(request, `"mode"`) || !strings.Contains(request, "control") {
		t.Errorf("multi-line request was truncated: %q", request)
	}
	if response != "APIResponse<Occupancy>" {
		t.Errorf("response = %q", response)
	}
	if !strings.Contains(params, "second parameter") {
		t.Errorf("multi-line params were truncated: %q", params)
	}
	if notes != "An empty mode defaults to control." {
		t.Errorf("notes = %q", notes)
	}
}

// TestGenerateRejectsUnknownResponseType keeps the generator from silently
// emitting an empty schema when a Response: comment references a type that was
// renamed or moved to a package that is not indexed.
func TestGenerateRejectsUnknownResponseType(t *testing.T) {
	root := t.TempDir()
	files := map[string]string{
		"webserver/server.go": `package webserver

func register(e any) {
	e.GET("/api/v1/devices", listHandler)
}

// Lists devices.
//
// Request: none
// Response: APIResponse<MissingDevice>
func listHandler(c any) {}
`,
		"webserver/cluster/master.go": "package cluster\n",
		"webserver/device/device.go":  "package device\n",
		"webserver/apidoc/apidoc.go":  "package apidoc\n",
		"internal/update/update.go":   "package update\n",
	}
	for name, content := range files {
		path := filepath.Join(root, name)
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}

	_, err := Generate(root)
	if err == nil {
		t.Fatal("expected an unresolved type error")
	}
	if !strings.Contains(err.Error(), "MissingDevice") {
		t.Fatalf("expected MissingDevice in error, got %v", err)
	}
}
