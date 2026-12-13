package apidocgen

import (
	"encoding/json"
	"fmt"
	"strings"
)

// parseResponse turns a Response: comment into a schema expression. The kind is
// "json" for the normal API envelope, or "websocket"/"stream"/"raw" for
// transports that OpenAPI cannot model directly.
func parseResponse(raw string) (*schemaExpr, string) {
	s := strings.TrimSpace(raw)
	switch {
	case strings.HasPrefix(s, "APIResponse<"):
		inner := strings.TrimSpace(strings.TrimSuffix(strings.TrimPrefix(s, "APIResponse<"), ">"))
		return envelope(parseValue(inner)), "json"
	case strings.HasPrefix(s, "APIResponse{"):
		inner := strings.TrimSpace(strings.TrimPrefix(s, "APIResponse"))
		if !hasOuter(inner, '{', '}') {
			return anyWithDescription(s), "raw"
		}
		object := parseObject(inner[1 : len(inner)-1])
		var data *schemaExpr
		for _, field := range object.fields {
			if field.name == "data" {
				data = field.typ
				if field.hasExample {
					data.example = field.example
					data.hasExample = true
				}
			}
		}
		if data != nil && data.kind == exprNone {
			data = nil
		}
		return envelope(data), "json"
	case strings.HasPrefix(s, "WebSocket"):
		inner := strings.TrimSpace(strings.TrimPrefix(s, "WebSocket"))
		if hasOuter(inner, '<', '>') {
			inner = inner[1 : len(inner)-1]
			return parseValue(inner), "websocket"
		}
		return anyWithDescription(s), "websocket"
	case strings.HasPrefix(s, "Stream"):
		return anyWithDescription(s), "stream"
	default:
		return anyWithDescription(s), "raw"
	}
}

// envelope builds the {code, message, data} wrapper used by every JSON
// endpoint. A nil data expression means the endpoint returns no payload. No
// example is attached here: the same wrapper tags the 4xx/5xx responses, where
// a `message: "ok"` sample would contradict the status. buildResponses adds
// the success example only to 2xx responses.
func envelope(data *schemaExpr) *schemaExpr {
	fields := []schemaField{
		{name: "code", typ: primitiveExpr("integer"), required: true},
		{name: "message", typ: primitiveExpr("string"), required: true},
	}
	if data != nil && data.kind != exprNone {
		fields = append(fields, schemaField{name: "data", typ: data, required: true})
	}
	return &schemaExpr{kind: exprObject, fields: fields}
}

// parseResponseAlt parses a ResponseAlt: comment line:
//
//	application/xml string
func parseResponseAlt(raw string) (ResponseAlternate, error) {
	media, schema, ok := strings.Cut(strings.TrimSpace(raw), " ")
	media = strings.TrimSpace(media)
	schema = strings.TrimSpace(schema)
	if !ok || !strings.Contains(media, "/") || schema == "" {
		return ResponseAlternate{}, fmt.Errorf("invalid `ResponseAlt:` comment %q, want `<media type> <schema>`", raw)
	}
	return ResponseAlternate{ContentType: media, Schema: parseValue(schema), SchemaRaw: schema}, nil
}

// parseResponseAlts parses every ResponseAlt: line and rejects a media type
// that collides with the primary response or another alternate, which would
// otherwise silently overwrite the primary schema in the OpenAPI output.
func parseResponseAlts(raws []string, primaryContentType string) ([]ResponseAlternate, error) {
	seen := map[string]bool{primaryContentType: true}
	var alternates []ResponseAlternate
	for _, raw := range raws {
		alternate, err := parseResponseAlt(raw)
		if err != nil {
			return nil, err
		}
		if seen[alternate.ContentType] {
			return nil, fmt.Errorf("duplicate response media type %q", alternate.ContentType)
		}
		seen[alternate.ContentType] = true
		alternates = append(alternates, alternate)
	}
	return alternates, nil
}

// responseContentType is the media type of the primary response.
func responseContentType(kind string) string {
	if kind == "stream" {
		return "application/octet-stream"
	}
	return "application/json"
}

// parseRequest parses the Request: comment. A JSON body is returned as an
// expression; query/multipart/websocket endpoints keep their prose so the
// generated description is not lost.
func parseRequest(raw string) (*schemaExpr, string) {
	s := strings.TrimSpace(raw)
	switch {
	case s == "" || strings.EqualFold(s, "none"):
		return nil, ""
	case strings.HasPrefix(s, "JSON "):
		inner := strings.TrimSpace(strings.TrimPrefix(s, "JSON "))
		return parseValue(inner), ""
	case strings.HasPrefix(s, "query"):
		return nil, s
	case strings.HasPrefix(s, "multipart"):
		return nil, s
	case strings.HasPrefix(s, "WebSocket"):
		return nil, s
	default:
		return anyWithDescription(s), s
	}
}

func primitiveExpr(name string) *schemaExpr {
	return &schemaExpr{kind: exprPrimitive, primitive: name}
}

func anyWithDescription(text string) *schemaExpr {
	return &schemaExpr{kind: exprAny, description: strings.TrimSpace(text)}
}

// parseValue parses one schema expression from a comment. It supports arrays,
// inline objects, named Go types, primitive names and oneOf with "or".
func parseValue(raw string) *schemaExpr {
	s := strings.TrimSpace(raw)
	if s == "" {
		return &schemaExpr{kind: exprAny}
	}
	// `Type = <JSON value>` attaches the example shown in the docs page.
	if schemaRaw, exampleRaw, ok := splitFirstTopLevel(s, "="); ok {
		expr := parseValue(schemaRaw)
		expr.example, expr.hasExample = parseExampleLiteral(exampleRaw)
		return expr
	}
	if parts := splitTopLevel(s, " or "); len(parts) > 1 {
		out := &schemaExpr{kind: exprOneOf}
		for _, part := range parts {
			out.variants = append(out.variants, parseValue(part))
		}
		return out
	}
	switch strings.ToLower(s) {
	case "none", "null":
		return &schemaExpr{kind: exprNone}
	case "string":
		return primitiveExpr("string")
	case "boolean", "bool":
		return primitiveExpr("boolean")
	case "integer", "int":
		return primitiveExpr("integer")
	case "number", "float", "double":
		return primitiveExpr("number")
	}
	// Go slice syntax []T (including nested [][]T); the closing bracket is at
	// the end of T, not at the end of the expression like an inline [T] value.
	if strings.HasPrefix(s, "[]") {
		return &schemaExpr{kind: exprArray, elem: parseValue(strings.TrimSpace(s[2:]))}
	}
	if hasOuter(s, '[', ']') {
		inner := strings.TrimSpace(s[1 : len(s)-1])
		return &schemaExpr{kind: exprArray, elem: parseValue(inner)}
	}
	if hasOuter(s, '{', '}') {
		return parseObject(s[1 : len(s)-1])
	}
	// NamedType{field hints}: the Go type is authoritative, so the hints are
	// dropped.
	if index := strings.Index(s, "{"); index > 0 && isTypeName(strings.TrimSpace(s[:index])) {
		return &schemaExpr{kind: exprRef, ref: parseTypeRef(strings.TrimSpace(s[:index]))}
	}
	if isTypeName(s) {
		return &schemaExpr{kind: exprRef, ref: parseTypeRef(s)}
	}
	return anyWithDescription(s)
}

// parseObject parses the inside of {...}. A single <key>: Type entry is a map;
// otherwise every entry becomes a required or optional property.
func parseObject(raw string) *schemaExpr {
	parts := splitTopLevel(strings.TrimSpace(raw), ",")
	fields := make([]schemaField, 0, len(parts))
	for _, part := range parts {
		part = strings.TrimSpace(part)
		if part == "" {
			continue
		}
		key, value, ok := splitFirstTopLevel(part, ":")
		if !ok {
			name := cleanFieldName(part)
			optional := strings.HasSuffix(name, "?")
			name = strings.TrimSuffix(name, "?")
			fields = append(fields, schemaField{name: name, typ: &schemaExpr{kind: exprAny}, required: !optional})
			continue
		}
		name := cleanFieldName(key)
		optional := strings.HasSuffix(name, "?")
		name = strings.TrimSuffix(name, "?")
		valueRaw, exampleRaw, withExample := splitFirstTopLevel(value, "=")
		if !withExample {
			valueRaw = value
		}
		var example any
		hasExample := false
		if withExample {
			example, hasExample = parseExampleLiteral(exampleRaw)
		}
		typ := parseValue(valueRaw)
		if strings.HasPrefix(name, "<") && strings.HasSuffix(name, ">") {
			// {<device_id>: Occupancy}
			if len(fields) == 0 && len(parts) == 1 {
				return &schemaExpr{kind: exprMap, additional: typ}
			}
			fields = append(fields, schemaField{name: "additionalProperties", typ: typ, required: false})
			continue
		}
		fields = append(fields, schemaField{name: name, typ: typ, required: !optional, example: example, hasExample: hasExample})
	}
	return &schemaExpr{kind: exprObject, fields: fields}
}

// parseExampleLiteral reads the value after `field: Type =` in an inline object
// comment. JSON literals keep their type; a bare word is used as a string.
func parseExampleLiteral(raw string) (any, bool) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return nil, false
	}
	var decoded any
	if err := json.Unmarshal([]byte(raw), &decoded); err == nil {
		return decoded, true
	}
	return strings.Trim(raw, "`'\""), true
}

func cleanFieldName(name string) string {
	name = strings.TrimSpace(name)
	name = strings.Trim(name, "`")
	name = strings.Trim(name, `"`)
	return name
}

func parseTypeRef(name string) typeRef {
	if index := strings.LastIndex(name, "."); index > 0 {
		return typeRef{pkg: name[:index], name: name[index+1:]}
	}
	return typeRef{name: name}
}

func isTypeName(value string) bool {
	if value == "" {
		return false
	}
	dot := false
	for i, r := range value {
		switch {
		case r == '.':
			if dot || i == 0 || i == len(value)-1 {
				return false
			}
			dot = true
		case r == '_' || (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z'):
		case r >= '0' && r <= '9':
			if i == 0 {
				return false
			}
		default:
			return false
		}
	}
	return true
}

func hasOuter(value string, open, close rune) bool {
	if len(value) < 2 || rune(value[0]) != open || rune(value[len(value)-1]) != close {
		return false
	}
	depth := 0
	inQuote := rune(0)
	for i, r := range value {
		if inQuote != 0 {
			if r == inQuote {
				inQuote = 0
			}
			continue
		}
		switch r {
		case '"', '\'', '`':
			inQuote = r
		case open:
			depth++
		case close:
			depth--
			if depth < 0 {
				return false
			}
			if depth == 0 && i != len(value)-1 {
				return false
			}
		}
	}
	return depth == 0
}

// splitTopLevel splits on a separator only when it is outside quotes and
// brackets, so {a: enum(x,y), b: {c: d}} keeps its inner commas.
func splitTopLevel(value, separator string) []string {
	var parts []string
	depth := 0
	inQuote := rune(0)
	start := 0
	for i, r := range value {
		if inQuote != 0 {
			if r == inQuote {
				inQuote = 0
			}
			continue
		}
		switch r {
		case '"', '\'', '`':
			inQuote = r
		case '{', '[', '(':
			depth++
		case '}', ']', ')':
			if depth > 0 {
				depth--
			}
		}
		if depth == 0 && inQuote == 0 && strings.HasPrefix(value[i:], separator) {
			parts = append(parts, value[start:i])
			start = i + len(separator)
		}
	}
	parts = append(parts, value[start:])
	return parts
}

func splitFirstTopLevel(value, separator string) (string, string, bool) {
	depth := 0
	inQuote := rune(0)
	for i, r := range value {
		if inQuote != 0 {
			if r == inQuote {
				inQuote = 0
			}
			continue
		}
		switch r {
		case '"', '\'', '`':
			inQuote = r
		case '{', '[', '(':
			depth++
		case '}', ']', ')':
			if depth > 0 {
				depth--
			}
		}
		if depth == 0 && inQuote == 0 && strings.HasPrefix(value[i:], separator) {
			return value[:i], value[i+len(separator):], true
		}
	}
	return "", "", false
}

type paramSpec struct {
	name        string
	in          string // path, query, header
	typ         string
	description string
	enum        []string
}

// parseParams parses an optional `Params:` comment line:
//
//	query platform: string enum(android,ios,harmony) "Optional platform filter."
func parseParams(raw string) []paramSpec {
	if strings.TrimSpace(raw) == "" {
		return nil
	}
	var out []paramSpec
	for _, part := range splitTopLevel(raw, ",") {
		part = strings.TrimSpace(part)
		if part == "" {
			continue
		}
		in := "query"
		for _, prefix := range []string{"query ", "path ", "header "} {
			if strings.HasPrefix(part, prefix) {
				in = strings.TrimSuffix(prefix, " ")
				part = strings.TrimSpace(strings.TrimPrefix(part, prefix))
				break
			}
		}
		name, rest, ok := splitFirstTopLevel(part, ":")
		if !ok {
			name = part
			rest = ""
		}
		param := paramSpec{name: strings.TrimSpace(name), in: in, typ: "string"}
		rest = strings.TrimSpace(rest)
		if start := strings.Index(rest, "enum("); start >= 0 {
			end := strings.Index(rest[start:], ")")
			if end >= 0 {
				values := rest[start+len("enum(") : start+end]
				for _, value := range strings.Split(values, ",") {
					value = strings.TrimSpace(value)
					if value != "" {
						param.enum = append(param.enum, value)
					}
				}
				rest = strings.TrimSpace(rest[:start] + rest[start+end+1:])
			}
		}
		if start := strings.Index(rest, `"`); start >= 0 {
			if end := strings.LastIndex(rest, `"`); end > start {
				param.description = rest[start+1 : end]
				rest = strings.TrimSpace(rest[:start] + rest[end+1:])
			}
		}
		if rest != "" {
			param.typ = rest
		}
		out = append(out, param)
	}
	return out
}
