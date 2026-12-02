package webserver

import (
	"net/http"

	"github.com/labstack/echo/v4"
)

// docRoutes registers an endpoint and its documentation in one call. The route
// table is the only list of endpoints: adding a route here adds it to
// /api/v1/docs and to the OpenAPI document, and the summary is a positional
// argument, so a route cannot be registered without one.
type docRoutes struct {
	e     *echo.Echo
	byKey map[string]*DocEndpoint
}

func newDocRoutes(e *echo.Echo) *docRoutes {
	return &docRoutes{e: e, byKey: map[string]*DocEndpoint{}}
}

// GET registers a GET route and returns its documentation for the chained
// helpers (desc, params, body, resp).
func (d *docRoutes) GET(path string, handler echo.HandlerFunc, summary string, auth DocAuth, middleware ...echo.MiddlewareFunc) *DocEndpoint {
	d.e.GET(path, handler, middleware...)
	return d.register(http.MethodGet, path, summary, auth)
}

func (d *docRoutes) POST(path string, handler echo.HandlerFunc, summary string, auth DocAuth, middleware ...echo.MiddlewareFunc) *DocEndpoint {
	d.e.POST(path, handler, middleware...)
	return d.register(http.MethodPost, path, summary, auth)
}

func (d *docRoutes) PUT(path string, handler echo.HandlerFunc, summary string, auth DocAuth, middleware ...echo.MiddlewareFunc) *DocEndpoint {
	d.e.PUT(path, handler, middleware...)
	return d.register(http.MethodPut, path, summary, auth)
}

func (d *docRoutes) PATCH(path string, handler echo.HandlerFunc, summary string, auth DocAuth, middleware ...echo.MiddlewareFunc) *DocEndpoint {
	d.e.PATCH(path, handler, middleware...)
	return d.register(http.MethodPatch, path, summary, auth)
}

func (d *docRoutes) DELETE(path string, handler echo.HandlerFunc, summary string, auth DocAuth, middleware ...echo.MiddlewareFunc) *DocEndpoint {
	d.e.DELETE(path, handler, middleware...)
	return d.register(http.MethodDelete, path, summary, auth)
}

// Any registers the route for every method Echo's Any covers.
func (d *docRoutes) Any(path string, handler echo.HandlerFunc, summary string, auth DocAuth, middleware ...echo.MiddlewareFunc) *DocEndpoint {
	d.e.Any(path, handler, middleware...)
	return d.register("ANY", path, summary, auth)
}

// document records documentation for a route another package registered on
// this server (the cluster package owns its own echo calls). It is the only
// way to describe a route this package cannot register itself.
func (d *docRoutes) document(method, path, summary string, auth DocAuth) *DocEndpoint {
	return d.register(method, path, summary, auth)
}

func (d *docRoutes) register(method, path, summary string, auth DocAuth) *DocEndpoint {
	normalized := normalizeDocPath(path)
	endpoint := &DocEndpoint{
		Method:    method,
		Path:      normalized,
		Tag:       docTagForPath(path),
		Auth:      auth,
		Transport: DocTransportHTTP,
		Summary:   summary,
	}
	d.byKey[docKey(method, normalized)] = endpoint
	return endpoint
}

// documented returns the documentation registered for a route.
func (d *docRoutes) documented(method, path string) (*DocEndpoint, bool) {
	endpoint, ok := d.byKey[docKey(method, normalizeDocPath(path))]
	return endpoint, ok
}
