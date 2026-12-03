package apidocgen

import (
	"os"
	"path/filepath"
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

// Lists devices.
//
// Request: none
// Response: []Device
func listHandler(c any) {}

// Returns a device.
//
// Request: none
// Response: Device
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
}
