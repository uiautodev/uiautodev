package apidocgen

import (
	"encoding/json"
	"go/ast"
	"go/token"
	"reflect"
	"sort"
	"strconv"
	"strings"
)

// schemaKind identifies the shape of a schema expression. A schema expression
// is either parsed from a handler doc comment or built from a Go type.
type schemaKind int

const (
	exprAny schemaKind = iota
	exprRef
	exprPrimitive
	exprArray
	exprObject
	exprMap
	exprOneOf
	exprNone
)

// typeRef points at a named Go type. Pkg is the package name used in the doc
// comment (for example "device" in device.Node).
type typeRef struct {
	pkg  string
	name string
}

// schemaField is one object property. Embedded fields are flattened before the
// schema is rendered, so they never reach the OpenAPI output.
type schemaField struct {
	name       string
	typ        *schemaExpr
	required   bool
	doc        string
	embedded   bool
	example    any
	hasExample bool
}

// schemaExpr is the intermediate representation shared by Go types and the
// Request:/Response: comment expressions.
type schemaExpr struct {
	kind        schemaKind
	ref         typeRef
	primitive   string
	format      string
	elem        *schemaExpr
	fields      []schemaField
	additional  *schemaExpr
	variants    []*schemaExpr
	description string
	example     any
	hasExample  bool
}

type goType struct {
	pkg        string
	name       string
	doc        string
	isStruct   bool
	fields     []schemaField
	enum       []string
	underlying *schemaExpr
	// alias is set for `type A = B` declarations and points at B so the
	// registry can resolve the alias to the declaring type.
	alias *typeRef
}

func (t *goType) key() string { return t.pkg + "." + t.name }

type typeRegistry struct {
	types      map[string]*goType
	byName     map[string][]*goType
	components map[string]map[string]any
	built      map[string]bool
	names      map[string]string
}

func newTypeRegistry(packages map[string]*packageInfo) *typeRegistry {
	r := &typeRegistry{
		types:      map[string]*goType{},
		byName:     map[string][]*goType{},
		components: map[string]map[string]any{},
		built:      map[string]bool{},
		names:      map[string]string{},
	}
	for _, info := range packages {
		for _, t := range info.types {
			r.types[t.key()] = t
		}
	}
	r.resolveAliases()
	seenTypes := map[*goType]bool{}
	for _, t := range r.types {
		if seenTypes[t] {
			continue
		}
		seenTypes[t] = true
		r.byName[t.name] = append(r.byName[t.name], t)
	}
	for key, t := range r.types {
		if len(r.byName[t.name]) == 1 {
			r.names[key] = t.name
		} else {
			r.names[key] = t.pkg + "." + t.name
		}
	}
	r.flattenEmbedded()
	return r
}

// resolveAliases points every type alias at the type it refers to, so schemas
// use the declaring type's name and fields.
func (r *typeRegistry) resolveAliases() {
	for key, t := range r.types {
		seen := map[string]bool{key: true}
		for t.alias != nil {
			target := r.lookup(*t.alias, t.pkg)
			if target == nil || seen[target.key()] {
				break
			}
			t = target
			seen[t.key()] = true
		}
		r.types[key] = t
	}
}

// lookup resolves a named type. An unqualified name is first looked up in the
// current package, then across every indexed package when the name is unique.
func (r *typeRegistry) lookup(ref typeRef, currentPkg string) *goType {
	if ref.pkg != "" {
		return r.types[ref.pkg+"."+ref.name]
	}
	if currentPkg != "" {
		if t := r.types[currentPkg+"."+ref.name]; t != nil {
			return t
		}
	}
	if list := r.byName[ref.name]; len(list) == 1 {
		return list[0]
	}
	return nil
}

func (r *typeRegistry) componentName(t *goType) string {
	return r.names[t.key()]
}

// ensureComponent registers t in components/schemas and returns its name. The
// built flag is set before the body is generated so a recursive type such as
// device.Node resolves back to its own $ref instead of recursing forever.
func (r *typeRegistry) ensureComponent(t *goType) string {
	name := r.componentName(t)
	if r.built[name] {
		return name
	}
	r.built[name] = true
	r.components[name] = r.buildComponent(t)
	return name
}

func (r *typeRegistry) buildComponent(t *goType) map[string]any {
	if !t.isStruct {
		schema := r.schemaFor(t.underlying, t.pkg)
		if len(t.enum) > 0 {
			schema = map[string]any{"type": "string", "enum": stringsToAny(t.enum)}
		}
		if t.doc != "" {
			schema["description"] = t.doc
		}
		return schema
	}
	return r.objectSchema(t.fields, t.doc)
}

// objectSchema turns struct fields into an object schema. Field docs become
// property descriptions; omitempty fields are left out of required.
func (r *typeRegistry) objectSchema(fields []schemaField, doc string) map[string]any {
	properties := map[string]any{}
	required := make([]string, 0, len(fields))
	for _, field := range fields {
		if field.embedded || field.name == "" {
			continue
		}
		prop := r.schemaFor(field.typ, "")
		if field.doc != "" {
			prop["description"] = field.doc
		}
		if field.hasExample {
			prop["example"] = normalizeExample(field.example, prop)
		}
		properties[field.name] = prop
		if field.required {
			required = append(required, field.name)
		}
	}
	out := map[string]any{"type": "object"}
	if doc != "" {
		out["description"] = doc
	}
	if len(properties) > 0 {
		out["properties"] = properties
	}
	if len(required) > 0 {
		out["required"] = required
	}
	return out
}

// schemaFor renders a schema expression. currentPkg is only used to resolve an
// unqualified named type; it is empty once expressions come from comments.
func (r *typeRegistry) schemaFor(expr *schemaExpr, currentPkg string) map[string]any {
	if expr == nil || expr.kind == exprNone {
		return map[string]any{}
	}
	out := map[string]any{}
	switch expr.kind {
	case exprAny:
		// Any JSON value; an optional description is the only useful hint.
	case exprPrimitive:
		out["type"] = expr.primitive
		if expr.format != "" {
			out["format"] = expr.format
		}
	case exprRef:
		t := r.lookup(expr.ref, currentPkg)
		if t == nil {
			// Unknown external type: keep the document honest instead of
			// inventing fields.
			break
		}
		out["$ref"] = "#/components/schemas/" + r.ensureComponent(t)
	case exprArray:
		out["type"] = "array"
		out["items"] = r.schemaFor(expr.elem, currentPkg)
	case exprObject:
		object := r.objectSchema(expr.fields, "")
		for key, value := range object {
			out[key] = value
		}
	case exprMap:
		out["type"] = "object"
		out["additionalProperties"] = r.schemaFor(expr.additional, currentPkg)
	case exprOneOf:
		variants := make([]any, 0, len(expr.variants))
		for _, variant := range expr.variants {
			variants = append(variants, r.schemaFor(variant, currentPkg))
		}
		out["oneOf"] = variants
	}
	if expr.description != "" {
		out["description"] = expr.description
	}
	if expr.hasExample {
		out["example"] = normalizeExample(expr.example, out)
	}
	return out
}

// normalizeExample keeps an example compatible with its schema type. A struct
// tag such as `example:"0"` on a string field decodes as a JSON number, which
// would otherwise emit {"type":"string","example":0} and break OpenAPI
// validators and SDK generators. String schemas keep numbers and booleans as
// text; other schema types are left alone because an example is already
// expected to carry the right JSON type.
func normalizeExample(example any, schema map[string]any) any {
	if schema["type"] != "string" {
		return example
	}
	switch value := example.(type) {
	case string:
		return value
	case float64:
		return strconv.FormatFloat(value, 'f', -1, 64)
	case bool:
		return strconv.FormatBool(value)
	}
	return example
}

func (r *typeRegistry) flattenEmbedded() {
	for _, t := range r.types {
		if !t.isStruct {
			continue
		}
		t.fields = r.flattenFields(t, map[string]bool{t.key(): true})
	}
}

func (r *typeRegistry) flattenFields(t *goType, seen map[string]bool) []schemaField {
	out := make([]schemaField, 0, len(t.fields))
	for _, field := range t.fields {
		if !field.embedded {
			out = append(out, field)
			continue
		}
		switch field.typ.kind {
		case exprRef:
			inner := r.lookup(field.typ.ref, t.pkg)
			if inner == nil || !inner.isStruct || seen[inner.key()] {
				continue
			}
			seen[inner.key()] = true
			out = append(out, r.flattenFields(inner, seen)...)
		case exprObject:
			out = append(out, field.typ.fields...)
		}
	}
	return out
}

// missingTypes reports named types referenced by Request:/Response: comments
// that are not declared in one of the indexed packages. A typo would otherwise
// silently produce an empty schema.
func (r *typeRegistry) missingTypes(routes []Route) []string {
	missing := map[string]bool{}
	for _, route := range routes {
		r.collectMissing(route.Request, route.Pkg, missing)
		r.collectMissing(route.Response, route.Pkg, missing)
	}
	names := make([]string, 0, len(missing))
	for name := range missing {
		names = append(names, name)
	}
	sort.Strings(names)
	return names
}

func (r *typeRegistry) collectMissing(expr *schemaExpr, currentPkg string, out map[string]bool) {
	if expr == nil {
		return
	}
	switch expr.kind {
	case exprRef:
		if r.lookup(expr.ref, currentPkg) == nil {
			name := expr.ref.name
			if expr.ref.pkg != "" {
				name = expr.ref.pkg + "." + expr.ref.name
			}
			out[name] = true
		}
	case exprArray:
		r.collectMissing(expr.elem, currentPkg, out)
	case exprMap:
		r.collectMissing(expr.additional, currentPkg, out)
	case exprObject:
		for _, field := range expr.fields {
			r.collectMissing(field.typ, currentPkg, out)
		}
	case exprOneOf:
		for _, variant := range expr.variants {
			r.collectMissing(variant, currentPkg, out)
		}
	}
}

func stringsToAny(values []string) []any {
	out := make([]any, len(values))
	for i, value := range values {
		out[i] = value
	}
	return out
}

// astTypeToExpr converts a Go type expression into a schema expression.
func astTypeToExpr(expr ast.Expr, pkg string) *schemaExpr {
	return astTypeToExprWithLocals(expr, pkg, nil)
}

// astTypeToExprWithLocals also resolves types declared inside the handler body,
// such as the `type request struct{...}` used by the cluster slave handlers.
func astTypeToExprWithLocals(expr ast.Expr, pkg string, locals map[string]ast.Expr) *schemaExpr {
	if locals != nil {
		if ident, ok := expr.(*ast.Ident); ok {
			if local, ok := locals[ident.Name]; ok {
				return astTypeToExprWithLocals(local, pkg, locals)
			}
		}
	}
	switch e := expr.(type) {
	case *ast.Ident:
		switch e.Name {
		case "string":
			return &schemaExpr{kind: exprPrimitive, primitive: "string"}
		case "bool":
			return &schemaExpr{kind: exprPrimitive, primitive: "boolean"}
		case "int", "int8", "int16", "int32", "int64",
			"uint", "uint8", "uint16", "uint32", "uint64", "uintptr", "rune",
			"byte":
			return &schemaExpr{kind: exprPrimitive, primitive: "integer"}
		case "float32", "float64":
			return &schemaExpr{kind: exprPrimitive, primitive: "number"}
		case "any":
			return &schemaExpr{kind: exprAny}
		default:
			return &schemaExpr{kind: exprRef, ref: typeRef{pkg: pkg, name: e.Name}}
		}
	case *ast.SelectorExpr:
		qualifier, ok := e.X.(*ast.Ident)
		if !ok {
			return &schemaExpr{kind: exprAny}
		}
		switch {
		case qualifier.Name == "time" && e.Sel.Name == "Time":
			return &schemaExpr{kind: exprPrimitive, primitive: "string", format: "date-time"}
		case qualifier.Name == "time" && e.Sel.Name == "Duration":
			return &schemaExpr{kind: exprPrimitive, primitive: "integer", format: "int64"}
		case qualifier.Name == "json" && e.Sel.Name == "RawMessage":
			return &schemaExpr{kind: exprAny}
		}
		return &schemaExpr{kind: exprRef, ref: typeRef{pkg: qualifier.Name, name: e.Sel.Name}}
	case *ast.StarExpr:
		return astTypeToExprWithLocals(e.X, pkg, locals)
	case *ast.ParenExpr:
		return astTypeToExprWithLocals(e.X, pkg, locals)
	case *ast.Ellipsis:
		return astTypeToExprWithLocals(e.Elt, pkg, locals)
	case *ast.ArrayType:
		if e.Len == nil {
			if ident, ok := e.Elt.(*ast.Ident); ok && (ident.Name == "byte" || ident.Name == "uint8") {
				return &schemaExpr{kind: exprPrimitive, primitive: "string", format: "byte"}
			}
		}
		return &schemaExpr{kind: exprArray, elem: astTypeToExprWithLocals(e.Elt, pkg, locals)}
	case *ast.MapType:
		return &schemaExpr{kind: exprMap, additional: astTypeToExprWithLocals(e.Value, pkg, locals)}
	case *ast.InterfaceType:
		return &schemaExpr{kind: exprAny}
	case *ast.StructType:
		return &schemaExpr{kind: exprObject, fields: parseStructFieldsWithLocals(e, pkg, locals)}
	}
	return &schemaExpr{kind: exprAny}
}

type jsonTagInfo struct {
	name      string
	omitempty bool
	skip      bool
}

func parseJSONTag(tag *ast.BasicLit) jsonTagInfo {
	if tag == nil {
		return jsonTagInfo{}
	}
	raw, err := strconv.Unquote(tag.Value)
	if err != nil {
		return jsonTagInfo{}
	}
	value := reflect.StructTag(raw).Get("json")
	if value == "" {
		return jsonTagInfo{}
	}
	parts := strings.Split(value, ",")
	info := jsonTagInfo{name: parts[0]}
	if info.name == "-" {
		info.skip = true
		return info
	}
	for _, option := range parts[1:] {
		if option == "omitempty" {
			info.omitempty = true
		}
	}
	return info
}

// parseExampleTag reads the `example:"..."` struct tag. JSON values keep their
// type (objects, arrays, numbers, booleans); anything else is used verbatim as
// a string.
func parseExampleTag(tag *ast.BasicLit) (any, bool) {
	if tag == nil {
		return nil, false
	}
	raw, err := strconv.Unquote(tag.Value)
	if err != nil {
		return nil, false
	}
	value, ok := reflect.StructTag(raw).Lookup("example")
	if !ok {
		return nil, false
	}
	var decoded any
	if err := json.Unmarshal([]byte(value), &decoded); err == nil {
		return decoded, true
	}
	return value, true
}

func parseStructFields(st *ast.StructType, pkg string) []schemaField {
	return parseStructFieldsWithLocals(st, pkg, nil)
}

func parseStructFieldsWithLocals(st *ast.StructType, pkg string, locals map[string]ast.Expr) []schemaField {
	fields := make([]schemaField, 0, len(st.Fields.List))
	for _, field := range st.Fields.List {
		if len(field.Names) == 0 {
			fields = append(fields, schemaField{
				typ:      astTypeToExprWithLocals(field.Type, pkg, locals),
				embedded: true,
				doc:      commentText(field.Doc),
			})
			continue
		}
		tag := parseJSONTag(field.Tag)
		if tag.skip {
			continue
		}
		typ := astTypeToExprWithLocals(field.Type, pkg, locals)
		doc := commentText(field.Doc)
		if doc == "" {
			doc = commentText(field.Comment)
		}
		example, hasExample := parseExampleTag(field.Tag)
		// Pointer fields carry optional semantics in request bodies even when
		// they omit omitempty: nil means "leave the value unchanged".
		_, isPointer := field.Type.(*ast.StarExpr)
		for _, name := range field.Names {
			jsonName := tag.name
			if jsonName == "" {
				jsonName = name.Name
			}
			fields = append(fields, schemaField{
				name:       jsonName,
				typ:        typ,
				required:   !tag.omitempty && !isPointer,
				doc:        doc,
				example:    example,
				hasExample: hasExample,
			})
		}
	}
	return fields
}

func commentText(group *ast.CommentGroup) string {
	if group == nil {
		return ""
	}
	text := strings.TrimSpace(group.Text())
	return strings.Join(strings.Fields(text), " ")
}

// collectTypeDecl records a type declaration and any doc comment on it.
func collectTypeDecl(info *packageInfo, decl *ast.GenDecl, spec *ast.TypeSpec) {
	doc := commentText(spec.Doc)
	if doc == "" {
		doc = commentText(decl.Doc)
	}
	t := &goType{pkg: info.name, name: spec.Name.Name, doc: doc}
	switch typ := spec.Type.(type) {
	case *ast.StructType:
		t.isStruct = true
		t.fields = parseStructFields(typ, info.name)
	default:
		t.underlying = astTypeToExpr(typ, info.name)
		if spec.Assign.IsValid() && t.underlying.kind == exprRef {
			ref := t.underlying.ref
			t.alias = &ref
		}
	}
	info.types[spec.Name.Name] = t
}

// collectEnumConsts records the string values of custom string types. It
// follows a const block so `A Type = "a"; B = "b"` keeps the type of A.
func collectEnumConsts(info *packageInfo, decl *ast.GenDecl) {
	lastType := ""
	for _, spec := range decl.Specs {
		valueSpec, ok := spec.(*ast.ValueSpec)
		if !ok {
			continue
		}
		typeName := ""
		if ident, ok := valueSpec.Type.(*ast.Ident); ok {
			typeName = ident.Name
		} else if valueSpec.Type != nil {
			typeName = ""
		} else {
			typeName = lastType
		}
		if ident, ok := valueSpec.Type.(*ast.Ident); ok {
			lastType = ident.Name
		}
		if typeName == "" {
			continue
		}
		for i, value := range valueSpec.Values {
			if i >= len(valueSpec.Names) {
				continue
			}
			lit, ok := value.(*ast.BasicLit)
			if !ok || lit.Kind != token.STRING {
				continue
			}
			text, err := strconv.Unquote(lit.Value)
			if err != nil {
				continue
			}
			key := info.name + "." + typeName
			info.enums[key] = append(info.enums[key], text)
		}
	}
}

// attachEnums copies collected const values onto their string types.
func attachEnums(packages map[string]*packageInfo) {
	for _, info := range packages {
		for key, values := range info.enums {
			if t := info.types[strings.TrimPrefix(key, info.name+".")]; t != nil {
				t.enum = append([]string(nil), values...)
			}
		}
	}
}
