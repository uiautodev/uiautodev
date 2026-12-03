// Package apidoc exposes the HTTP API inventory used by the built-in docs page
// and by coding agents. The route table itself is generated from the Echo
// registrations and their handler comments (see cmd/generate-api-docs); this
// package only filters the committed inventory against the routes the running
// server actually registered so the page never lists a deleted endpoint.
package apidoc

import (
	"net/http"
	"strings"

	"github.com/labstack/echo/v4"
)

// Route describes one HTTP endpoint. Summary, Request, Response and Notes come
// from the handler doc comment so the docs cannot drift away from the code.
type Route struct {
	Method     string `json:"method"`
	Path       string `json:"path"`
	Summary    string `json:"summary"`
	Request    string `json:"request"`
	Response   string `json:"response"`
	Notes      string `json:"notes,omitempty"`
	Deprecated bool   `json:"deprecated,omitempty"`
}

// Spec is the payload returned by GET /api/v1/docs.
type Spec struct {
	Routes []Route `json:"routes"`
}

// response mirrors the webserver API envelope. It is duplicated here because
// the apidoc package must not import webserver (webserver imports apidoc).
type response struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
	Data    Spec   `json:"data"`
}

// Generated returns a copy of the committed inventory. Tests use it to detect
// a stale spec.gen.go after a route was added or removed.
func Generated() []Route {
	out := make([]Route, len(generatedRoutes))
	copy(out, generatedRoutes)
	return out
}

// InScope reports whether path documents an HTTP API or stream endpoint. The
// proxies, MCP transport and plugin assets are internal transports and are
// deliberately left out of the page.
func InScope(path string) bool {
	return strings.HasPrefix(path, "/api/") || strings.HasPrefix(path, "/stream/")
}

// FromRoutes keeps only generated routes that the server still registers, in
// the generated order. It also drops methods Echo adds implicitly (HEAD), so
// the output is exactly what the generator saw.
func FromRoutes(registered []*echo.Route) []Route {
	type key struct{ method, path string }
	live := make(map[key]bool, len(registered))
	for _, r := range registered {
		if InScope(r.Path) {
			live[key{r.Method, r.Path}] = true
		}
	}
	out := make([]Route, 0, len(generatedRoutes))
	for _, r := range generatedRoutes {
		if !InScope(r.Path) {
			continue
		}
		if live[key{r.Method, r.Path}] {
			out = append(out, r)
		}
	}
	return out
}

// Serves the live-filtered API inventory used by the built-in documentation page.
//
// Request: none
// Response: APIResponse{data: {routes: [{method, path, summary, request, response, notes, deprecated}]}}
func Handler(e *echo.Echo) echo.HandlerFunc {
	return func(c echo.Context) error {
		return c.JSONPretty(http.StatusOK, response{
			Code:    0,
			Message: "ok",
			Data:    Spec{Routes: FromRoutes(e.Routes())},
		}, "  ")
	}
}
