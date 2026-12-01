package webserver

import (
	"net/http"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/labstack/echo/v4"

	"github.com/uiautodev/uiautodev/version"
)

// DocTag groups related endpoints in the API documentation.
type DocTag string

const (
	DocTagSystem  DocTag = "system"
	DocTagAccess  DocTag = "access"
	DocTagDevices DocTag = "devices"
	DocTagApps    DocTag = "apps"
	DocTagUI      DocTag = "ui"
	DocTagStream  DocTag = "stream"
	DocTagPlugins DocTag = "plugins"
	DocTagMarket  DocTag = "market"
	DocTagOpenAI  DocTag = "openai"
	DocTagJev     DocTag = "jev"
	DocTagMCP     DocTag = "mcp"
	DocTagCluster DocTag = "cluster"
	DocTagProxy   DocTag = "proxy"
)

// DocTagList lists every documentation group.
var DocTagList = []DocTag{
	DocTagSystem,
	DocTagAccess,
	DocTagDevices,
	DocTagApps,
	DocTagUI,
	DocTagStream,
	DocTagPlugins,
	DocTagMarket,
	DocTagOpenAI,
	DocTagJev,
	DocTagMCP,
	DocTagCluster,
	DocTagProxy,
}

// Valid reports whether the tag is a supported group.
func (t DocTag) Valid() bool {
	for _, tag := range DocTagList {
		if t == tag {
			return true
		}
	}
	return false
}

// DocTagInfo describes one documentation group.
type DocTagInfo struct {
	Key         DocTag `json:"key"`
	Description string `json:"description"`
}

// DocAuth is the credential check an endpoint applies beyond the global
// middleware.
type DocAuth string

const (
	DocAuthPublic       DocAuth = "public"
	DocAuthSession      DocAuth = "session"
	DocAuthManagement   DocAuth = "management"
	DocAuthMCP          DocAuth = "mcp"
	DocAuthDesktopToken DocAuth = "desktop_token"
	DocAuthSlaveToken   DocAuth = "slave_token"
)

// DocAuthList lists every supported auth kind.
var DocAuthList = []DocAuth{
	DocAuthPublic,
	DocAuthSession,
	DocAuthManagement,
	DocAuthMCP,
	DocAuthDesktopToken,
	DocAuthSlaveToken,
}

// Valid reports whether the auth kind is supported.
func (a DocAuth) Valid() bool {
	for _, auth := range DocAuthList {
		if a == auth {
			return true
		}
	}
	return false
}

// DocTransport is how an endpoint exchanges data with the client.
type DocTransport string

const (
	DocTransportHTTP      DocTransport = "http"
	DocTransportWebSocket DocTransport = "websocket"
	DocTransportStream    DocTransport = "stream"
)

// DocTransportList lists every supported transport.
var DocTransportList = []DocTransport{DocTransportHTTP, DocTransportWebSocket, DocTransportStream}

// Valid reports whether the transport is supported.
func (t DocTransport) Valid() bool {
	for _, transport := range DocTransportList {
		if t == transport {
			return true
		}
	}
	return false
}

// DocParamLocation is where a parameter is read from.
type DocParamLocation string

const (
	DocParamPath   DocParamLocation = "path"
	DocParamQuery  DocParamLocation = "query"
	DocParamHeader DocParamLocation = "header"
)

// DocParamLocationList lists every supported parameter location.
var DocParamLocationList = []DocParamLocation{DocParamPath, DocParamQuery, DocParamHeader}

// Valid reports whether the location is supported.
func (l DocParamLocation) Valid() bool {
	for _, location := range DocParamLocationList {
		if l == location {
			return true
		}
	}
	return false
}

// DocValueType is the JSON type of a parameter or body field.
type DocValueType string

const (
	DocTypeString  DocValueType = "string"
	DocTypeInteger DocValueType = "integer"
	DocTypeNumber  DocValueType = "number"
	DocTypeBoolean DocValueType = "boolean"
	DocTypeObject  DocValueType = "object"
	DocTypeArray   DocValueType = "array"
)

// DocValueTypeList lists every supported JSON type.
var DocValueTypeList = []DocValueType{
	DocTypeString,
	DocTypeInteger,
	DocTypeNumber,
	DocTypeBoolean,
	DocTypeObject,
	DocTypeArray,
}

// Valid reports whether the value type is supported.
func (t DocValueType) Valid() bool {
	for _, valueType := range DocValueTypeList {
		if t == valueType {
			return true
		}
	}
	return false
}

// DocParam describes a path, query or header parameter.
type DocParam struct {
	Name        string           `json:"name"`
	In          DocParamLocation `json:"in"`
	Type        DocValueType     `json:"type"`
	Required    bool             `json:"required"`
	Description string           `json:"description,omitempty"`
	Default     any              `json:"default,omitempty"`
	Enum        []string         `json:"enum,omitempty"`
	Example     any              `json:"example,omitempty"`
}

// DocField describes one field of a JSON request body.
type DocField struct {
	Name        string       `json:"name"`
	Type        DocValueType `json:"type"`
	Required    bool         `json:"required"`
	Description string       `json:"description,omitempty"`
	Enum        []string     `json:"enum,omitempty"`
}

// DocBody describes a request body.
type DocBody struct {
	ContentType string     `json:"content_type"`
	Description string     `json:"description,omitempty"`
	Fields      []DocField `json:"fields,omitempty"`
	Example     any        `json:"example,omitempty"`
}

// DocResponse describes one possible response.
type DocResponse struct {
	Status      int    `json:"status"`
	Description string `json:"description,omitempty"`
	Example     any    `json:"example,omitempty"`
}

// DocEndpoint is one documented route.
type DocEndpoint struct {
	Method      string        `json:"method"`
	Path        string        `json:"path"`
	Tag         DocTag        `json:"tag"`
	Summary     string        `json:"summary"`
	Description string        `json:"description,omitempty"`
	Auth        DocAuth       `json:"auth"`
	Transport   DocTransport  `json:"transport"`
	Params      []DocParam    `json:"params,omitempty"`
	Body        *DocBody      `json:"body,omitempty"`
	Responses   []DocResponse `json:"responses,omitempty"`
	Deprecated  bool          `json:"deprecated,omitempty"`
}

// DocCatalog is the payload of GET /api/v1/docs.
type DocCatalog struct {
	Version     string        `json:"version"`
	GeneratedAt time.Time     `json:"generated_at"`
	Tags        []DocTagInfo  `json:"tags"`
	Endpoints   []DocEndpoint `json:"endpoints"`
}

// newDoc starts an endpoint definition; the helper methods below keep the
// registry readable.
func newDoc(method, path string, tag DocTag, auth DocAuth, summary string) DocEndpoint {
	return DocEndpoint{
		Method:    strings.ToUpper(method),
		Path:      path,
		Tag:       tag,
		Auth:      auth,
		Transport: DocTransportHTTP,
		Summary:   summary,
	}
}

func (d DocEndpoint) desc(description string) DocEndpoint {
	d.Description = description
	return d
}

func (d DocEndpoint) params(params ...DocParam) DocEndpoint {
	d.Params = append(d.Params, params...)
	return d
}

func (d DocEndpoint) body(body *DocBody) DocEndpoint {
	d.Body = body
	return d
}

func (d DocEndpoint) resp(responses ...DocResponse) DocEndpoint {
	d.Responses = append(d.Responses, responses...)
	return d
}

func (d DocEndpoint) websocket() DocEndpoint {
	d.Transport = DocTransportWebSocket
	return d
}

func (d DocEndpoint) stream() DocEndpoint {
	d.Transport = DocTransportStream
	return d
}

var (
	docPathParamPattern  = regexp.MustCompile(`:([A-Za-z0-9_]+)`)
	docBraceParamPattern = regexp.MustCompile(`\{([^}/]+)\}`)
)

// normalizeDocPath converts Echo parameter syntax into the brace syntax used by
// the documentation and OpenAPI.
func normalizeDocPath(path string) string {
	normalized := docPathParamPattern.ReplaceAllString(path, `{$1}`)
	normalized = strings.ReplaceAll(normalized, "/*", "/{path}")
	return normalized
}

// docKey identifies an endpoint in the metadata registry.
func docKey(method, path string) string {
	return strings.ToUpper(method) + " " + path
}

// docTagForPath infers a group for routes without metadata.
func docTagForPath(path string) DocTag {
	for _, rule := range docTagPrefixRules {
		if strings.HasPrefix(path, rule.prefix) {
			return rule.tag
		}
	}
	return DocTagSystem
}

type docTagPrefixRule struct {
	prefix string
	tag    DocTag
}

// docTagPrefixRules is ordered from the most specific prefix to the least.
var docTagPrefixRules = []docTagPrefixRule{
	{"/api/v1/access", DocTagAccess},
	{"/api/v1/presence", DocTagAccess},
	{"/api/v1/devices/", DocTagDevices},
	{"/api/v1/devices", DocTagDevices},
	{"/api/v1/ui", DocTagUI},
	{"/api/v1/mcp", DocTagMCP},
	{"/api/v1/plugins", DocTagPlugins},
	{"/api/v1/market", DocTagMarket},
	{"/api/v1/openai", DocTagOpenAI},
	{"/api/v1/jev", DocTagJev},
	{"/api/v1/cluster", DocTagCluster},
	{"/api/v1", DocTagSystem},
	{"/stream", DocTagStream},
	{"/proxy", DocTagProxy},
	{"/mcp", DocTagMCP},
	{"/plugins", DocTagPlugins},
	{"/plugin-", DocTagPlugins},
}

// docMethodRank orders the methods inside a group.
func docMethodRank(method string) int {
	switch method {
	case http.MethodGet:
		return 0
	case http.MethodPost:
		return 1
	case http.MethodPut:
		return 2
	case http.MethodPatch:
		return 3
	case http.MethodDelete:
		return 4
	default:
		return 5
	}
}

// anyRouteMethods are the methods Echo's Any registers. A path registered with
// all of them is documented once as ANY.
var anyRouteMethods = []string{
	http.MethodGet,
	http.MethodPost,
	http.MethodPut,
	http.MethodPatch,
	http.MethodDelete,
}

// buildDocsCatalog merges the registered Echo routes with their metadata. Routes
// without metadata still appear, so the catalog can never silently omit an
// endpoint.
func buildDocsCatalog(e *echo.Echo) DocCatalog {
	catalog := DocCatalog{
		Version:     version.Version,
		GeneratedAt: time.Now().UTC(),
		Tags:        docTags,
		Endpoints:   []DocEndpoint{},
	}
	if e == nil {
		return catalog
	}

	metadata := make(map[string]DocEndpoint, len(apiEndpointDocs))
	for _, endpoint := range apiEndpointDocs {
		metadata[docKey(endpoint.Method, normalizeDocPath(endpoint.Path))] = endpoint
	}

	routesByPath := map[string]map[string]bool{}
	for _, route := range e.Routes() {
		if route.Path == "/*" {
			// The SPA catch-all is registered by the binary, not the API.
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

	add := func(method, path string) {
		endpoint, ok := metadata[docKey(method, path)]
		if !ok {
			endpoint = DocEndpoint{
				Method:    method,
				Path:      path,
				Tag:       docTagForPath(path),
				Summary:   method + " " + path,
				Auth:      DocAuthPublic,
				Transport: DocTransportHTTP,
			}
			if method == "ANY" {
				endpoint.Summary = path
			}
		}
		endpoint.Method = method
		endpoint.Path = path
		if endpoint.Tag == "" || !endpoint.Tag.Valid() {
			endpoint.Tag = docTagForPath(path)
		}
		if !endpoint.Auth.Valid() {
			endpoint.Auth = DocAuthPublic
		}
		if !endpoint.Transport.Valid() {
			endpoint.Transport = DocTransportHTTP
		}
		endpoint.Params = withAutoPathParams(endpoint.Params, path)
		catalog.Endpoints = append(catalog.Endpoints, endpoint)
	}

	for path, methods := range routesByPath {
		isAny := true
		for _, method := range anyRouteMethods {
			if !methods[method] {
				isAny = false
				break
			}
		}
		if isAny {
			add("ANY", path)
			continue
		}
		for method := range methods {
			add(method, path)
		}
	}

	tagIndex := make(map[DocTag]int, len(docTags))
	for i, tag := range docTags {
		tagIndex[tag.Key] = i
	}
	sort.SliceStable(catalog.Endpoints, func(i, j int) bool {
		left, right := catalog.Endpoints[i], catalog.Endpoints[j]
		leftIndex, ok := tagIndex[left.Tag]
		if !ok {
			leftIndex = len(docTags)
		}
		rightIndex, ok := tagIndex[right.Tag]
		if !ok {
			rightIndex = len(docTags)
		}
		if leftIndex != rightIndex {
			return leftIndex < rightIndex
		}
		if left.Path != right.Path {
			return left.Path < right.Path
		}
		return docMethodRank(left.Method) < docMethodRank(right.Method)
	})
	return catalog
}

// withAutoPathParams appends path parameters that the metadata omitted.
func withAutoPathParams(params []DocParam, path string) []DocParam {
	documented := make(map[string]bool, len(params))
	for _, param := range params {
		if param.In == DocParamPath {
			documented[param.Name] = true
		}
	}
	for _, match := range docBraceParamPattern.FindAllStringSubmatch(path, -1) {
		name := match[1]
		if documented[name] {
			continue
		}
		documented[name] = true
		params = append(params, docPathParam(name, "路径参数"))
	}
	return params
}

// apiDocsHandler serves GET /api/v1/docs.
func apiDocsHandler(e *echo.Echo) echo.HandlerFunc {
	return func(c echo.Context) error {
		return c.JSONPretty(http.StatusOK, APIResponse{
			Code:    0,
			Message: "ok",
			Data:    buildDocsCatalog(e),
		}, "  ")
	}
}

// openAPISpecHandler serves GET /api/v1/docs/openapi.json.
func openAPISpecHandler(e *echo.Echo) echo.HandlerFunc {
	return func(c echo.Context) error {
		return c.JSONPretty(http.StatusOK, buildOpenAPISpec(e), "  ")
	}
}

// buildOpenAPISpec renders the catalog as an OpenAPI 3.1 document so external
// tools can consume the same documentation.
func buildOpenAPISpec(e *echo.Echo) map[string]any {
	catalog := buildDocsCatalog(e)

	tags := make([]map[string]any, 0, len(catalog.Tags))
	for _, tag := range catalog.Tags {
		tags = append(tags, map[string]any{
			"name":        string(tag.Key),
			"description": tag.Description,
		})
	}

	paths := map[string]any{}
	for _, endpoint := range catalog.Endpoints {
		if endpoint.Method == "ANY" || endpoint.Method == "" {
			// OpenAPI has no catch-all method; the JSON catalog still lists them.
			continue
		}
		operations, _ := paths[endpoint.Path].(map[string]any)
		if operations == nil {
			operations = map[string]any{}
			paths[endpoint.Path] = operations
		}
		operation := map[string]any{
			"summary":     endpoint.Summary,
			"tags":        []string{string(endpoint.Tag)},
			"responses":   openAPIResponses(endpoint),
			"security":    openAPISecurity(endpoint.Auth),
			"description": endpoint.Description,
		}
		if params := openAPIParameters(endpoint.Params); len(params) > 0 {
			operation["parameters"] = params
		}
		if endpoint.Body != nil {
			operation["requestBody"] = openAPIRequestBody(endpoint.Body)
		}
		if endpoint.Deprecated {
			operation["deprecated"] = true
		}
		operations[strings.ToLower(endpoint.Method)] = operation
	}

	return map[string]any{
		"openapi": "3.1.0",
		"info": map[string]any{
			"title":       "UiautoDev API",
			"version":     catalog.Version,
			"description": "UiautoDev HTTP API. This document is generated from the routes the running server registered.",
		},
		"servers": []map[string]any{{"url": "/"}},
		"tags":    tags,
		"paths":   paths,
		"components": map[string]any{
			"securitySchemes": map[string]any{
				"sessionCookie": map[string]any{
					"type": "apiKey",
					"in":   "cookie",
					"name": authCookieName,
				},
				"managementAuth": map[string]any{
					"type":   "http",
					"scheme": "bearer",
				},
				"mcpToken": map[string]any{
					"type":   "http",
					"scheme": "bearer",
				},
				"desktopToken": map[string]any{
					"type": "apiKey",
					"in":   "header",
					"name": apiTokenHeader,
				},
				"slaveToken": map[string]any{
					"type":   "http",
					"scheme": "bearer",
				},
			},
		},
	}
}

// openAPISecurity maps a documentation auth kind to OpenAPI security
// requirements.
func openAPISecurity(auth DocAuth) []map[string][]string {
	switch auth {
	case DocAuthManagement:
		// The desktop build replaces the management password with the
		// per-process API token.
		return []map[string][]string{{"managementAuth": {}}, {"desktopToken": {}}}
	case DocAuthMCP:
		return []map[string][]string{{"mcpToken": {}}}
	case DocAuthDesktopToken:
		return []map[string][]string{{"desktopToken": {}}}
	case DocAuthSlaveToken:
		return []map[string][]string{{"slaveToken": {}}}
	case DocAuthSession:
		return []map[string][]string{{"sessionCookie": {}}}
	default:
		return []map[string][]string{}
	}
}

// openAPIParameters renders parameters, skipping auto-added duplicates.
func openAPIParameters(params []DocParam) []map[string]any {
	out := make([]map[string]any, 0, len(params))
	for _, param := range params {
		item := map[string]any{
			"name":     param.Name,
			"in":       string(param.In),
			"required": param.Required,
			"schema":   map[string]any{"type": string(param.Type)},
		}
		if param.Description != "" {
			item["description"] = param.Description
		}
		if len(param.Enum) > 0 {
			item["schema"].(map[string]any)["enum"] = param.Enum
		}
		if param.Example != nil {
			item["example"] = param.Example
		}
		out = append(out, item)
	}
	return out
}

// openAPIRequestBody renders a documented request body.
func openAPIRequestBody(body *DocBody) map[string]any {
	contentType := body.ContentType
	if contentType == "" {
		contentType = "application/json"
	}
	media := map[string]any{
		"schema": docBodySchema(body),
	}
	if body.Example != nil {
		media["example"] = body.Example
	}
	item := map[string]any{
		"content": map[string]any{contentType: media},
	}
	if body.Description != "" {
		item["description"] = body.Description
	}
	return item
}

// docBodySchema turns the documented fields into a JSON schema object.
func docBodySchema(body *DocBody) map[string]any {
	properties := map[string]any{}
	var required []string
	for _, field := range body.Fields {
		property := map[string]any{"type": string(field.Type)}
		if field.Description != "" {
			property["description"] = field.Description
		}
		if len(field.Enum) > 0 {
			property["enum"] = field.Enum
		}
		properties[field.Name] = property
		if field.Required {
			required = append(required, field.Name)
		}
	}
	schema := map[string]any{
		"type":       "object",
		"properties": properties,
	}
	if len(required) > 0 {
		schema["required"] = required
	}
	return schema
}

// openAPIResponses renders the documented responses, falling back to a generic
// success response.
func openAPIResponses(endpoint DocEndpoint) map[string]any {
	responses := map[string]any{}
	if len(endpoint.Responses) == 0 {
		responses["200"] = map[string]any{"description": "ok"}
		return responses
	}
	for _, response := range endpoint.Responses {
		item := map[string]any{
			"description": response.Description,
		}
		if response.Description == "" {
			item["description"] = http.StatusText(response.Status)
		}
		if response.Example != nil {
			item["content"] = map[string]any{
				"application/json": map[string]any{"example": response.Example},
			}
		}
		responses[strconv.Itoa(response.Status)] = item
	}
	return responses
}
