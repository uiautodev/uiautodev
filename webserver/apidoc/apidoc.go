// Package apidoc exposes the generated OpenAPI 3.1 document used by the
// built-in documentation page and by coding agents. The document is generated
// from the Echo registrations and their handler comments (see
// cmd/generate-api-docs), so it cannot drift away from the code.
package apidoc

import (
	_ "embed"
	"net/http"

	"github.com/labstack/echo/v4"
)

//go:embed openapi.gen.json
var openAPISpec []byte

// Spec returns the committed OpenAPI document.
func Spec() []byte {
	return openAPISpec
}

// Serves the generated OpenAPI 3.1 document as application/json.
//
// Request: none
// Response: OpenAPI 3.1 JSON document
func Handler(c echo.Context) error {
	return c.Blob(http.StatusOK, "application/json; charset=UTF-8", openAPISpec)
}
