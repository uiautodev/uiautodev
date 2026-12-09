package webserver

import (
	"bytes"
	"encoding/base64"
	"errors"
	"image/png"
	"net/http"

	"github.com/labstack/echo/v4"

	"github.com/uiautodev/uiautodev/webserver/device"
)

// Captures a PNG screenshot of the device.
//
// Request: none
// Response: APIResponse<string>
//
// The data field is a base64-encoded PNG image.
func deviceScreenshotHandler(c echo.Context) error {
	deviceId := c.Param("device_id")
	dev, err := device.NewDevice(deviceId)
	if err != nil {
		return c.JSONPretty(http.StatusBadRequest, APIResponse{Code: 400, Message: "invalid device: " + err.Error()}, "  ")
	}
	img, err := dev.Screenshot()
	if err != nil {
		return c.JSONPretty(http.StatusInternalServerError, APIResponse{Code: 500, Message: "failed to take screenshot: " + err.Error()}, "  ")
	}

	// Encode image to PNG buffer
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		return c.JSONPretty(http.StatusInternalServerError, APIResponse{Code: 500, Message: "failed to encode image: " + err.Error()}, "  ")
	}

	// Convert to base64
	base64Str := base64.StdEncoding.EncodeToString(buf.Bytes())

	return c.JSONPretty(http.StatusOK, APIResponse{
		Code:    0,
		Message: "image/png in base64 format",
		Data:    base64Str,
	}, "  ")
}

// Lists the displays or screens available on the device.
//
// Request: none
// Response: APIResponse<[]device.Screen>
func deviceScreensHandler(c echo.Context) error {
	deviceId := c.Param("device_id")
	dev, err := device.NewDevice(deviceId)
	if err != nil {
		return c.JSONPretty(http.StatusBadRequest, APIResponse{Code: 400, Message: "invalid device: " + err.Error()}, "  ")
	}

	screens, err := dev.GetScreens()
	if err != nil {
		return c.JSONPretty(http.StatusInternalServerError, APIResponse{Code: 500, Message: "failed to get screens: " + err.Error()}, "  ")
	}

	return c.JSONPretty(http.StatusOK, APIResponse{
		Code:    0,
		Message: "ok",
		Data:    screens,
	}, "  ")
}

// UITreeFormat selects how the UI hierarchy is encoded in the response.
type UITreeFormat string

const (
	// UITreeFormatJSON wraps the tree in the usual APIResponse envelope.
	UITreeFormatJSON UITreeFormat = "json"
	// UITreeFormatXML returns the raw Android-style XML dump.
	UITreeFormatXML UITreeFormat = "xml"
)

// Valid reports whether the format is supported.
func (f UITreeFormat) Valid() bool {
	switch f {
	case UITreeFormatJSON, UITreeFormatXML:
		return true
	}
	return false
}

// Returns the UI hierarchy of the device.
//
// Request: query `backend`: `yadb` or `uiautomator` (Android only)
// Params: query backend: string enum(yadb,uiautomator) "Android UI tree backend.", query format: string enum(json,xml) "Response encoding; json returns the APIResponse envelope."
// Response: APIResponse<device.Node>
//
// yadb only dumps the focused window, while uiautomator dumps every window on
// Android 12+. When omitted, the server prefers the multi-window dump.
//
// With `format=xml` the response body is the raw XML dump
// (`application/xml`) instead of the JSON envelope, so callers can save it as
// a file without a second request.
func deviceUITreeHandler(c echo.Context) error {
	format := UITreeFormat(c.QueryParam("format"))
	if format == "" {
		format = UITreeFormatJSON
	}
	if !format.Valid() {
		return c.JSONPretty(http.StatusBadRequest, APIResponse{Code: 400, Message: "invalid format: " + string(format)}, "  ")
	}

	deviceId := c.Param("device_id")
	dev, err := device.NewDevice(deviceId)
	if err != nil {
		return c.JSONPretty(http.StatusBadRequest, APIResponse{Code: 400, Message: "invalid device: " + err.Error()}, "  ")
	}

	backend := device.UITreeBackend(c.QueryParam("backend"))
	switch backend {
	case "", device.UITreeBackendYadb, device.UITreeBackendUiautomator:
	default:
		return c.JSONPretty(http.StatusBadRequest, APIResponse{Code: 400, Message: "invalid backend: " + string(backend)}, "  ")
	}

	tree, err := dev.GetUITreeWithBackend(backend)
	if err != nil {
		return c.JSONPretty(http.StatusInternalServerError, APIResponse{Code: 500, Message: err.Error()}, "  ")
	}

	if format == UITreeFormatXML {
		xmlContent, err := tree.ToXML()
		if err != nil {
			return c.JSONPretty(http.StatusInternalServerError, APIResponse{Code: 500, Message: err.Error()}, "  ")
		}
		return c.Blob(http.StatusOK, "application/xml; charset=utf-8", []byte(xmlContent))
	}

	return c.JSONPretty(http.StatusOK, APIResponse{Code: 0, Message: "ok", Data: tree}, "  ")
}

// UIXMLRequest represents the request body for UI tree XML conversion.
type UIXMLRequest struct {
	UTree *device.Node `json:"uitree"`
}

// Converts a UI tree to Android-style XML.
//
// Request: JSON UIXMLRequest
// Response: APIResponse<string>
//
// The data field is the Android-style XML string.
func uiXMLHandler(c echo.Context) error {
	var req UIXMLRequest
	if err := c.Bind(&req); err != nil {
		return c.JSONPretty(http.StatusBadRequest, APIResponse{Code: 400, Message: "invalid request: " + err.Error()}, "  ")
	}

	if req.UTree == nil {
		return c.JSONPretty(http.StatusBadRequest, APIResponse{Code: 400, Message: "uitree is required"}, "  ")
	}

	xmlContent, err := req.UTree.ToXML()
	if err != nil {
		return c.JSONPretty(http.StatusInternalServerError, APIResponse{Code: 500, Message: err.Error()}, "  ")
	}

	return c.JSONPretty(http.StatusOK, APIResponse{Code: 0, Message: "ok", Data: xmlContent}, "  ")
}

// XPathQueryRequest represents the request body for XPath query
type XPathQueryRequest struct {
	XPath string       `json:"xpath"`
	UTree *device.Node `json:"uitree"`
}

// Runs an XPath query against a UI tree.
//
// Request: JSON XPathQueryRequest
// Response: APIResponse<[]device.Node>
func uiXPathQueryHandler(c echo.Context) error {
	var req XPathQueryRequest
	if err := c.Bind(&req); err != nil {
		return c.JSONPretty(http.StatusBadRequest, APIResponse{Code: 400, Message: "invalid request: " + err.Error()}, "  ")
	}

	if req.XPath == "" {
		return c.JSONPretty(http.StatusBadRequest, APIResponse{Code: 400, Message: "xpath is required"}, "  ")
	}

	if req.UTree == nil {
		return c.JSONPretty(http.StatusBadRequest, APIResponse{Code: 400, Message: "uitree is required"}, "  ")
	}

	matchedNodes, err := device.FindNodesByXPathInTree(req.UTree, req.XPath)
	if err != nil {
		if errors.Is(err, device.ErrInvalidXPath) {
			return c.JSONPretty(http.StatusBadRequest, APIResponse{Code: 400, Message: err.Error()}, "  ")
		}
		return c.JSONPretty(http.StatusInternalServerError, APIResponse{Code: 500, Message: err.Error()}, "  ")
	}

	return c.JSONPretty(http.StatusOK, APIResponse{Code: 0, Message: "ok", Data: matchedNodes}, "  ")
}
