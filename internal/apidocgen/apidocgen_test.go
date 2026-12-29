package apidocgen

import (
	"go/ast"
	"go/parser"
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
		"webserver/cluster/master.go":              "package cluster\n",
		"webserver/device/device.go":               "package device\n",
		"webserver/device/internal/core/core.go":   "package core\n",
		"webserver/device/internal/uitree/node.go": "package uitree\n",
		"webserver/emulator/emulator.go":           "package emulator\n",
		"webserver/apidoc/apidoc.go":               "package apidoc\n",
		"internal/update/update.go":                "package update\n",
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

// TestStructTagExamplesReachComponentSchema keeps the documentation example
// block from falling back to placeholder values when a field carries an
// `example` tag.
func TestStructTagExamplesReachComponentSchema(t *testing.T) {
	expr, err := parser.ParseExpr("struct {\n" +
		"\tID string `json:\"id\" example:\"n-1\"`\n" +
		"\tProps map[string]string `json:\"props\" example:\"{\\\"text\\\":\\\"Sign in\\\"}\"`\n" +
		"\tCount int `json:\"count\" example:\"3\"`\n" +
		"}")
	if err != nil {
		t.Fatalf("parse struct: %v", err)
	}
	st, ok := expr.(*ast.StructType)
	if !ok {
		t.Fatalf("parsed %T, want *ast.StructType", expr)
	}
	fields := parseStructFields(st, "device")
	registry := newTypeRegistry(nil)
	schema := registry.objectSchema(fields, "")
	properties, ok := schema["properties"].(map[string]any)
	if !ok {
		t.Fatalf("schema has no properties: %+v", schema)
	}
	if got := properties["id"].(map[string]any)["example"]; got != "n-1" {
		t.Errorf("id example = %#v, want n-1", got)
	}
	props := properties["props"].(map[string]any)["example"]
	if got := props.(map[string]any)["text"]; got != "Sign in" {
		t.Errorf("props example = %#v", props)
	}
	if got := properties["count"].(map[string]any)["example"]; got != float64(3) {
		t.Errorf("count example = %#v, want 3", got)
	}
}

// TestStructTagExampleKeepsFieldType guards a numeric-looking example on a
// string field: `example:"0"` decodes as a JSON number, but Screen.id really is
// the string "0", so the rendered schema must stay type string with a string
// example.
func TestStructTagExampleKeepsFieldType(t *testing.T) {
	expr, err := parser.ParseExpr("struct {\n" +
		"\tID string `json:\"id\" example:\"0\"`\n" +
		"}")
	if err != nil {
		t.Fatalf("parse struct: %v", err)
	}
	st := expr.(*ast.StructType)
	registry := newTypeRegistry(nil)
	schema := registry.objectSchema(parseStructFields(st, "device"), "")
	id := schema["properties"].(map[string]any)["id"].(map[string]any)
	if got := id["type"]; got != "string" {
		t.Errorf("id type = %#v, want string", got)
	}
	if got := id["example"]; got != "0" {
		t.Errorf("id example = %#v, want the string \"0\"", got)
	}
}

// TestErrorResponsesHaveNoSuccessExample keeps the envelope's `message: "ok"`
// sample on 2xx responses only; error responses share the envelope schema and
// would otherwise contradict their status.
func TestErrorResponsesHaveNoSuccessExample(t *testing.T) {
	response, _ := parseResponse(`APIResponse<{ok: boolean}>`)
	route := Route{
		Method:       "GET",
		Path:         "/api/v1/things",
		Pkg:          "webserver",
		Response:     response,
		ResponseKind: "json",
		ErrorStatus:  []int{400, 401, 500},
	}
	registry := newTypeRegistry(nil)
	responses := buildResponses(route, registry)

	messageExample := func(code string) (any, bool) {
		response, ok := responses[code].(map[string]any)
		if !ok {
			t.Fatalf("response %s is missing: %+v", code, responses)
		}
		content := response["content"].(map[string]any)["application/json"].(map[string]any)
		schema := content["schema"].(map[string]any)
		properties, ok := schema["properties"].(map[string]any)
		if !ok {
			t.Fatalf("response %s schema has no properties: %+v", code, schema)
		}
		message, ok := properties["message"].(map[string]any)
		if !ok {
			t.Fatalf("response %s has no message property: %+v", code, properties)
		}
		example, hasExample := message["example"]
		return example, hasExample
	}

	if example, ok := messageExample("200"); !ok || example != "ok" {
		t.Errorf("200 message example = %#v (present %v), want %q", example, ok, "ok")
	}
	for _, code := range []string{"400", "401", "500"} {
		if example, ok := messageExample(code); ok {
			t.Errorf("%s message example = %#v, want none", code, example)
		}
	}
}

// TestInlineCommentExamples keeps `field: Type = value` from being parsed as
// part of the type, and keeps the example attached to the rendered schema.
func TestInlineCommentExamples(t *testing.T) {
	response, kind := parseResponse(`APIResponse<{locale: string = "zh-CN", count: integer = 2}>`)
	if kind != "json" {
		t.Fatalf("kind = %q, want json", kind)
	}
	registry := newTypeRegistry(nil)
	schema := registry.schemaFor(response, "")
	data, ok := schema["properties"].(map[string]any)["data"].(map[string]any)
	if !ok {
		t.Fatalf("data schema = %+v", schema["properties"])
	}
	properties := data["properties"].(map[string]any)
	if got := properties["locale"].(map[string]any)["example"]; got != "zh-CN" {
		t.Errorf("locale example = %#v", got)
	}
	if got := properties["count"].(map[string]any)["example"]; got != float64(2) {
		t.Errorf("count example = %#v", got)
	}
}

// TestTopLevelCommentExample covers the `Type = value` form used by endpoints
// whose payload is a plain string, such as the screenshot response.
func TestTopLevelCommentExample(t *testing.T) {
	response, _ := parseResponse(`APIResponse<string = "hello">`)
	registry := newTypeRegistry(nil)
	schema := registry.schemaFor(response, "")
	data := schema["properties"].(map[string]any)["data"].(map[string]any)
	if got := data["example"]; got != "hello" {
		t.Errorf("data example = %#v", got)
	}
	if got := data["type"]; got != "string" {
		t.Errorf("data type = %#v", got)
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
	summary, request, response, notes, params, alternates, _, err := parseDoc([]string{
		"Creates a session.",
		"",
		"Request: JSON {",
		`  "mode": "control",`,
		"}",
		"Params: query device_id: string",
		"  and a second parameter line",
		"Response: APIResponse<Occupancy>",
		"ResponseAlt: application/xml string",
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
	if len(alternates) != 1 || alternates[0] != "application/xml string" {
		t.Errorf("alternates = %q", alternates)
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
		"webserver/cluster/master.go":              "package cluster\n",
		"webserver/device/device.go":               "package device\n",
		"webserver/device/internal/core/core.go":   "package core\n",
		"webserver/device/internal/uitree/node.go": "package uitree\n",
		"webserver/emulator/emulator.go":           "package emulator\n",
		"webserver/apidoc/apidoc.go":               "package apidoc\n",
		"internal/update/update.go":                "package update\n",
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

// TestBuildResponsesDeclaresAlternateMediaTypes keeps ResponseAlt: from being
// documentation-only: a 200 that can also return XML must list both media
// types so generated clients do not always parse the body as JSON.
func TestBuildResponsesDeclaresAlternateMediaTypes(t *testing.T) {
	alternate, err := parseResponseAlt("application/xml string")
	if err != nil {
		t.Fatalf("parseResponseAlt: %v", err)
	}
	response, kind := parseResponse("APIResponse<string>")
	route := Route{
		Response:     response,
		ResponseKind: kind,
		Alternates:   []ResponseAlternate{alternate},
	}

	entry, ok := buildResponses(route, newTypeRegistry(map[string]*packageInfo{}))["200"].(map[string]any)
	if !ok {
		t.Fatal("missing 200 response")
	}
	content, ok := entry["content"].(map[string]any)
	if !ok {
		t.Fatal("missing response content")
	}
	for _, contentType := range []string{"application/json", "application/xml"} {
		if _, ok := content[contentType].(map[string]any); !ok {
			t.Errorf("200 response does not declare %s: %+v", contentType, content)
		}
	}
	media := content["application/xml"].(map[string]any)
	schema, ok := media["schema"].(map[string]any)
	if !ok || schema["type"] != "string" {
		t.Errorf("application/xml schema = %+v, want string", media)
	}
}

// TestParseResponseAltRejectsMissingMediaType guards the comment grammar so a
// typo cannot silently drop the alternate representation.
func TestParseResponseAltRejectsMissingMediaType(t *testing.T) {
	for _, raw := range []string{"", "string", "application/xml"} {
		if _, err := parseResponseAlt(raw); err == nil {
			t.Errorf("parseResponseAlt(%q) succeeded, want an error", raw)
		}
	}
}

// TestParseResponseAltsRejectsDuplicateMediaTypes keeps an alternate from
// overwriting the primary schema or a previously declared alternate.
func TestParseResponseAltsRejectsDuplicateMediaTypes(t *testing.T) {
	for _, tt := range []struct {
		raws     []string
		primary  string
		conflict string
	}{
		{raws: []string{"application/json string"}, primary: "application/json", conflict: "application/json"},
		{raws: []string{"application/xml string", "application/xml string"}, primary: "application/json", conflict: "application/xml"},
	} {
		_, err := parseResponseAlts(tt.raws, tt.primary)
		if err == nil {
			t.Errorf("parseResponseAlts(%q, %q) succeeded, want an error", tt.raws, tt.primary)
			continue
		}
		if !strings.Contains(err.Error(), "duplicate response media type") ||
			!strings.Contains(err.Error(), tt.conflict) {
			t.Errorf("parseResponseAlts(%q, %q) error = %v", tt.raws, tt.primary, err)
		}
	}
}
