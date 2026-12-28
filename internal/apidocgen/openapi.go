package apidocgen

import (
	"encoding/json"
	"fmt"
	"sort"
	"strings"
)

// renderOpenAPI builds the OpenAPI 3.1 document served by the dashboard and
// written to webserver/apidoc/openapi.gen.json.
func renderOpenAPI(routes []Route, registry *typeRegistry) []byte {
	paths := map[string]map[string]any{}
	for _, route := range routes {
		path := toOpenAPIPath(route.Path)
		item, ok := paths[path]
		if !ok {
			item = map[string]any{}
			paths[path] = item
		}
		item[strings.ToLower(route.Method)] = buildOperation(route, registry)
	}

	document := map[string]any{
		"openapi": "3.1.0",
		"info": map[string]any{
			"title":   "UIAutoDev HTTP API",
			"version": "1.0.0",
			"description": "Generated from the Echo route registrations and handler doc comments. " +
				"Most JSON endpoints wrap their payload in {code, message, data}; " +
				"POST /api/v1/jev/decisions and POST /api/v1/openai/chat/completions " +
				"relay the provider response verbatim instead. GET /api/v1/devices and " +
				"GET /stream/devices are only registered when disable_device_listing is false.",
		},
		"servers": []any{map[string]any{"url": "/"}},
		"paths":   paths,
	}
	if len(registry.components) > 0 {
		document["components"] = map[string]any{"schemas": registry.components}
	}
	if tags := collectTags(routes); len(tags) > 0 {
		document["tags"] = tags
	}
	out, err := json.MarshalIndent(document, "", "  ")
	if err != nil {
		// The document only contains strings, maps, slices and numbers, so a
		// marshal failure is a programming error.
		panic(fmt.Sprintf("marshal openapi: %v", err))
	}
	return append(out, '\n')
}

func buildOperation(route Route, registry *typeRegistry) map[string]any {
	operation := map[string]any{
		"summary":     route.Summary,
		"operationId": operationID(route.Method, route.Path),
		"tags":        []any{tagForPath(route.Path)},
		"responses":   buildResponses(route, registry),
	}
	if route.Notes != "" {
		operation["description"] = route.Notes
	}
	if route.Deprecated {
		operation["deprecated"] = true
	}
	if params := buildParameters(route); len(params) > 0 {
		operation["parameters"] = params
	}
	if body := buildRequestBody(route, registry); body != nil {
		operation["requestBody"] = body
	}
	switch route.ResponseKind {
	case "websocket":
		operation["x-websocket"] = true
	case "stream":
		operation["x-stream"] = true
	}
	return operation
}

func buildParameters(route Route) []any {
	params := make([]any, 0, len(route.Params)+2)
	seen := map[string]bool{}
	add := func(spec paramSpec) {
		key := spec.in + " " + spec.name
		if seen[key] {
			return
		}
		seen[key] = true
		schema := map[string]any{"type": paramType(spec.typ)}
		if len(spec.enum) > 0 {
			schema["enum"] = stringsToAny(spec.enum)
		}
		param := map[string]any{
			"name":     spec.name,
			"in":       spec.in,
			"required": spec.in == "path",
			"schema":   schema,
		}
		if spec.description != "" {
			param["description"] = spec.description
		}
		params = append(params, param)
	}
	for _, name := range pathParamNames(route.Path) {
		add(paramSpec{name: name, in: "path", typ: "string"})
	}
	for _, spec := range route.Params {
		add(spec)
	}
	return params
}

func buildRequestBody(route Route, registry *typeRegistry) map[string]any {
	if route.Multipart {
		schema := map[string]any{
			"type":     "object",
			"required": []any{"file"},
			"properties": map[string]any{
				"file": map[string]any{"type": "string", "format": "binary"},
			},
		}
		media := map[string]any{"schema": schema}
		if route.RequestDesc != "" {
			media["description"] = route.RequestDesc
		}
		return map[string]any{
			"required": true,
			"content":  map[string]any{"multipart/form-data": media},
		}
	}
	if route.Request == nil {
		return nil
	}
	schema := registry.schemaFor(route.Request, route.Pkg)
	if len(schema) == 0 && route.RequestDesc == "" {
		return nil
	}
	media := map[string]any{"schema": schema}
	if route.RequestDesc != "" {
		media["description"] = route.RequestDesc
	}
	return map[string]any{"required": true, "content": map[string]any{"application/json": media}}
}

func buildResponses(route Route, registry *typeRegistry) map[string]any {
	responses := map[string]any{}
	status := route.Status
	if status == 0 {
		status = 200
	}
	contentType := responseContentType(route.ResponseKind)
	media := map[string]any{"schema": registry.schemaFor(route.Response, route.Pkg)}
	if isSuccessStatus(status) && route.ResponseKind == "json" {
		attachSuccessMessage(media["schema"])
	}
	if route.ResponseKind == "raw" && route.Response != nil && route.Response.description != "" {
		media["description"] = route.Response.description
	}
	content := map[string]any{contentType: media}
	for _, alternate := range route.Alternates {
		content[alternate.ContentType] = map[string]any{
			"schema": registry.schemaFor(alternate.Schema, route.Pkg),
		}
	}
	responses[fmt.Sprintf("%d", status)] = map[string]any{
		"description": statusDescription(status),
		"content":     content,
	}
	for _, code := range route.ErrorStatus {
		if code == status || responses[fmt.Sprintf("%d", code)] != nil {
			continue
		}
		responses[fmt.Sprintf("%d", code)] = map[string]any{
			"description": statusDescription(code),
			"content": map[string]any{
				"application/json": map[string]any{
					"schema": registry.schemaFor(envelope(nil), route.Pkg),
				},
			},
		}
	}
	return responses
}

func isSuccessStatus(status int) bool {
	return status >= 200 && status < 300
}

// attachSuccessMessage sets the `message: "ok"` sample on a successful
// {code, message, data} envelope. Error responses share the envelope shape, so
// the example is added per response instead of inside envelope().
func attachSuccessMessage(schema any) {
	object, ok := schema.(map[string]any)
	if !ok {
		return
	}
	properties, ok := object["properties"].(map[string]any)
	if !ok {
		return
	}
	message, ok := properties["message"].(map[string]any)
	if !ok {
		return
	}
	message["example"] = "ok"
}

func statusDescription(status int) string {
	switch status {
	case 200:
		return "OK"
	case 201:
		return "Created"
	case 202:
		return "Accepted"
	case 204:
		return "No Content"
	case 400:
		return "Bad Request"
	case 401:
		return "Unauthorized"
	case 403:
		return "Forbidden"
	case 404:
		return "Not Found"
	case 409:
		return "Conflict"
	case 500:
		return "Internal Server Error"
	case 502:
		return "Bad Gateway"
	case 503:
		return "Service Unavailable"
	default:
		return "Response"
	}
}

func paramType(name string) string {
	switch strings.ToLower(name) {
	case "int", "integer", "int64", "int32":
		return "integer"
	case "bool", "boolean":
		return "boolean"
	case "number", "float", "float64":
		return "number"
	default:
		return "string"
	}
}

func tagForPath(path string) string {
	if strings.HasPrefix(path, "/stream/") {
		return "stream"
	}
	trimmed := strings.TrimPrefix(path, "/api/v1/")
	if trimmed == path {
		trimmed = strings.TrimPrefix(path, "/api/")
	}
	segment := strings.SplitN(strings.Trim(trimmed, "/"), "/", 2)[0]
	switch segment {
	case "":
		return "api"
	case "openapi.json":
		return "docs"
	default:
		return segment
	}
}

func collectTags(routes []Route) []any {
	seen := map[string]bool{}
	var names []string
	for _, route := range routes {
		tag := tagForPath(route.Path)
		if !seen[tag] {
			seen[tag] = true
			names = append(names, tag)
		}
	}
	sort.Strings(names)
	out := make([]any, 0, len(names))
	for _, name := range names {
		out = append(out, map[string]any{"name": name})
	}
	return out
}

func toOpenAPIPath(path string) string {
	segments := strings.Split(path, "/")
	for i, segment := range segments {
		if strings.HasPrefix(segment, ":") {
			segments[i] = "{" + strings.TrimPrefix(segment, ":") + "}"
		}
		if segment == "*" {
			segments[i] = "{path}"
		}
	}
	return strings.Join(segments, "/")
}

func pathParamNames(path string) []string {
	var names []string
	for _, segment := range strings.Split(path, "/") {
		if strings.HasPrefix(segment, ":") {
			names = append(names, strings.TrimPrefix(segment, ":"))
		}
		if segment == "*" {
			names = append(names, "path")
		}
	}
	return names
}

func operationID(method, path string) string {
	var b strings.Builder
	b.WriteString(strings.ToLower(method))
	for _, segment := range strings.Split(path, "/") {
		segment = strings.Trim(segment, "{}:")
		if segment == "" {
			continue
		}
		if segment == "*" {
			segment = "path"
		}
		parts := strings.FieldsFunc(segment, func(r rune) bool {
			return r == '_' || r == '-' || r == '.'
		})
		for _, part := range parts {
			if part == "" {
				continue
			}
			b.WriteString(strings.ToUpper(part[:1]))
			b.WriteString(part[1:])
		}
	}
	return b.String()
}

// renderMarkdown writes the coding-agent reference. It intentionally lists the
// original Request:/Response: comments and adds a schema section with the
// resolved field tables.
func renderMarkdown(routes []Route, registry *typeRegistry) []byte {
	var b strings.Builder
	b.WriteString("# HTTP API\n\n")
	b.WriteString("<!-- Code generated by cmd/generate-api-docs; DO NOT EDIT. -->\n\n")
	b.WriteString("This reference is generated from the Echo route registrations in\n")
	b.WriteString("`webserver`, `webserver/cluster` and `webserver/device` plus the handler doc\n")
	b.WriteString("comments. The machine-readable OpenAPI 3.1 document is\n")
	b.WriteString("`webserver/apidoc/openapi.gen.json` and is served at\n")
	b.WriteString("`GET /openapi.json`. Only the `/api/`, `/stream/` and `/openapi.json`\n")
	b.WriteString("endpoints are listed; the proxy, MCP and plugin asset routes are internal\n")
	b.WriteString("transports.\n\n")
	b.WriteString("Most JSON endpoints wrap their payload in `{code, message, data}`; `code` is\n")
	b.WriteString("`0` on success and the HTTP status otherwise. `POST /api/v1/jev/decisions`\n")
	b.WriteString("and `POST /api/v1/openai/chat/completions` are exceptions: they relay the\n")
	b.WriteString("provider response verbatim without the envelope. `GET /api/v1/devices` and\n")
	b.WriteString("`GET /stream/devices` are only registered when `disable_device_listing` is\n")
	b.WriteString("false. WebSocket endpoints keep the same path but upgrade the connection.\n\n")

	b.WriteString("## Index\n\n")
	b.WriteString("| Method | Path | Description |\n")
	b.WriteString("| --- | --- | --- |\n")
	for _, route := range routes {
		summary := route.Summary
		if route.Deprecated {
			summary += " (deprecated)"
		}
		fmt.Fprintf(&b, "| %s | `%s` | %s |\n", route.Method, toOpenAPIPath(route.Path), escapeCell(summary))
	}
	b.WriteString("\n## Endpoints\n")

	currentTag := ""
	for _, route := range routes {
		tag := tagForPath(route.Path)
		if tag != currentTag {
			currentTag = tag
			fmt.Fprintf(&b, "\n### `%s`\n", tag)
		}
		fmt.Fprintf(&b, "\n#### `%s %s`\n\n", route.Method, toOpenAPIPath(route.Path))
		if route.Deprecated {
			b.WriteString("> Deprecated.\n\n")
		}
		b.WriteString(route.Summary + "\n\n")
		if len(route.Params) > 0 || len(pathParamNames(route.Path)) > 0 {
			b.WriteString("Parameters:\n")
			for _, name := range pathParamNames(route.Path) {
				fmt.Fprintf(&b, "- `%s` (path): string\n", name)
			}
			for _, param := range route.Params {
				fmt.Fprintf(&b, "- `%s` (%s): %s", param.name, param.in, param.typ)
				if len(param.enum) > 0 {
					fmt.Fprintf(&b, " (one of %s)", strings.Join(param.enum, ", "))
				}
				if param.description != "" {
					fmt.Fprintf(&b, " — %s", param.description)
				}
				b.WriteString("\n")
			}
			b.WriteString("\n")
		}
		if route.RequestRaw != "" {
			b.WriteString("- Request: " + route.RequestRaw + "\n")
		}
		b.WriteString("- Response: " + route.ResponseRaw + "\n")
		for _, alternate := range route.Alternates {
			b.WriteString("- Response (" + alternate.ContentType + "): " + alternate.SchemaRaw + "\n")
		}
		if route.Notes != "" {
			b.WriteString("- Notes: " + route.Notes + "\n")
		}
	}

	schemaNames := make([]string, 0, len(registry.components))
	for name := range registry.components {
		schemaNames = append(schemaNames, name)
	}
	sort.Strings(schemaNames)
	if len(schemaNames) > 0 {
		b.WriteString("\n## Schemas\n")
		for _, name := range schemaNames {
			schema := registry.components[name]
			fmt.Fprintf(&b, "\n### `%s`\n\n", name)
			if description, _ := schema["description"].(string); description != "" {
				b.WriteString(description + "\n\n")
			}
			properties, _ := schema["properties"].(map[string]any)
			if len(properties) == 0 {
				b.WriteString("```json\n" + schemaJSON(schema) + "\n```\n")
				continue
			}
			required := requiredSet(schema["required"])
			b.WriteString("| Field | Type | Required | Description |\n")
			b.WriteString("| --- | --- | --- | --- |\n")
			for _, field := range sortedKeys(properties) {
				prop, _ := properties[field].(map[string]any)
				fmt.Fprintf(&b, "| `%s` | %s | %s | %s |\n",
					field, schemaType(prop), yesNo(required[field]), escapeCell(schemaDescription(prop)))
			}
		}
	}
	return []byte(b.String())
}

func schemaJSON(schema map[string]any) string {
	out, _ := json.MarshalIndent(schema, "", "  ")
	return string(out)
}

func requiredSet(value any) map[string]bool {
	out := map[string]bool{}
	switch list := value.(type) {
	case []string:
		for _, item := range list {
			out[item] = true
		}
	case []any:
		for _, item := range list {
			if text, ok := item.(string); ok {
				out[text] = true
			}
		}
	}
	return out
}

func sortedKeys(values map[string]any) []string {
	keys := make([]string, 0, len(values))
	for key := range values {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	return keys
}

func schemaType(schema map[string]any) string {
	if ref, ok := schema["$ref"].(string); ok {
		name := strings.TrimPrefix(ref, "#/components/schemas/")
		return "[" + name + "](#" + schemaAnchor(name) + ")"
	}
	if variants, ok := schema["oneOf"].([]any); ok {
		parts := make([]string, 0, len(variants))
		for _, variant := range variants {
			if object, ok := variant.(map[string]any); ok {
				parts = append(parts, schemaType(object))
			}
		}
		return strings.Join(parts, " | ")
	}
	if typ, ok := schema["type"].(string); ok {
		switch typ {
		case "array":
			if items, ok := schema["items"].(map[string]any); ok {
				return "[]" + schemaType(items)
			}
			return "array"
		case "object":
			if additional, ok := schema["additionalProperties"].(map[string]any); ok {
				return "map[string]" + schemaType(additional)
			}
			return "object"
		default:
			return typ
		}
	}
	return "any"
}

func schemaDescription(schema map[string]any) string {
	if description, ok := schema["description"].(string); ok {
		return description
	}
	return ""
}

// schemaAnchor mirrors the GitHub heading anchor for a schema name.
func schemaAnchor(name string) string {
	var b strings.Builder
	for _, r := range strings.ToLower(name) {
		if (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') || r == '-' || r == '_' {
			b.WriteRune(r)
		}
	}
	return b.String()
}

func yesNo(value bool) string {
	if value {
		return "yes"
	}
	return "no"
}

func escapeCell(value string) string {
	return strings.ReplaceAll(strings.ReplaceAll(value, "|", "\\|"), "\n", " ")
}
