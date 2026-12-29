// Package apidocgen parses the Echo route registrations and their handler doc
// comments into the committed OpenAPI document (webserver/apidoc/openapi.gen.json)
// and the coding-agent reference (docs/api.md).
package apidocgen

import (
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
)

// Result holds the rendered outputs. Tests compare them byte for byte with the
// committed files to keep `go generate` reproducible.
type Result struct {
	Routes   []Route
	OpenAPI  []byte
	Markdown []byte
}

// Route is one documented endpoint. The schema expressions are resolved into
// components when the OpenAPI document is rendered.
type Route struct {
	Method       string
	Path         string
	Summary      string
	Pkg          string
	Request      *schemaExpr
	RequestRaw   string
	RequestDesc  string
	Response     *schemaExpr
	ResponseRaw  string
	ResponseKind string
	Alternates   []ResponseAlternate
	Params       []paramSpec
	Notes        string
	Deprecated   bool
	Multipart    bool
	Status       int
	ErrorStatus  []int
}

// ResponseAlternate is an extra representation served under the same response
// status, declared with a `ResponseAlt:` comment line.
type ResponseAlternate struct {
	ContentType string
	Schema      *schemaExpr
	SchemaRaw   string
}

// FindRoot walks up from dir until it finds the module's go.mod.
func FindRoot(dir string) (string, error) {
	abs, err := filepath.Abs(dir)
	if err != nil {
		return "", err
	}
	for {
		if _, err := os.Stat(filepath.Join(abs, "go.mod")); err == nil {
			return abs, nil
		}
		parent := filepath.Dir(abs)
		if parent == abs {
			return "", fmt.Errorf("go.mod not found above %s", dir)
		}
		abs = parent
	}
}

type docEntry struct {
	lines []string
	body  *ast.BlockStmt
}

type packageInfo struct {
	name   string
	funcs  map[string]docEntry
	consts map[string]string
	types  map[string]*goType
	enums  map[string][]string
}

var httpMethods = map[string]bool{
	"GET": true, "POST": true, "PUT": true,
	"PATCH": true, "DELETE": true,
}

// packageDirs are the packages whose functions and types may be referenced by
// the API. routeDirs are the packages whose files may register Echo routes;
// keeping the two lists explicit makes an unsupported registration form visible
// in review.
var (
	packageDirs = []string{
		"webserver",
		"webserver/cluster",
		"webserver/device",
		"webserver/device/internal/core",
		"webserver/emulator",
		"webserver/device/internal/uitree",
		"webserver/apidoc",
		"internal/update",
	}
	routeDirs = []string{"webserver", "webserver/cluster", "webserver/device"}
)

// Generate parses the repository and renders the API inventory.
func Generate(root string) (*Result, error) {
	packages, err := loadPackages(root)
	if err != nil {
		return nil, err
	}
	registry := newTypeRegistry(packages)

	routes, err := collectRoutes(root, packages)
	if err != nil {
		return nil, err
	}
	if missing := registry.missingTypes(routes); len(missing) > 0 {
		return nil, fmt.Errorf("unresolved API types: %s", strings.Join(missing, ", "))
	}
	sort.Slice(routes, func(i, j int) bool {
		if routes[i].Path != routes[j].Path {
			return routes[i].Path < routes[j].Path
		}
		return routes[i].Method < routes[j].Method
	})

	// Rendering the OpenAPI document populates the component registry that the
	// Markdown reference also uses, so keep the order explicit.
	openapi := renderOpenAPI(routes, registry)
	markdown := renderMarkdown(routes, registry)
	return &Result{Routes: routes, OpenAPI: openapi, Markdown: markdown}, nil
}

func loadPackages(root string) (map[string]*packageInfo, error) {
	fset := token.NewFileSet()
	out := map[string]*packageInfo{}
	for _, dir := range packageDirs {
		info := &packageInfo{
			funcs:  map[string]docEntry{},
			consts: map[string]string{},
			types:  map[string]*goType{},
			enums:  map[string][]string{},
		}
		entries, err := os.ReadDir(filepath.Join(root, dir))
		if err != nil {
			return nil, err
		}
		for _, entry := range entries {
			name := entry.Name()
			if entry.IsDir() || !strings.HasSuffix(name, ".go") || strings.HasSuffix(name, "_test.go") {
				continue
			}
			file, err := parser.ParseFile(fset, filepath.Join(root, dir, name), nil, parser.ParseComments)
			if err != nil {
				return nil, fmt.Errorf("parse %s: %w", name, err)
			}
			if info.name == "" {
				info.name = file.Name.Name
			}
			collectDecls(file, info)
		}
		if info.name == "" {
			return nil, fmt.Errorf("no Go files in %s", dir)
		}
		out[info.name] = info
	}
	attachEnums(out)
	return out, nil
}

func collectDecls(file *ast.File, info *packageInfo) {
	for _, decl := range file.Decls {
		switch d := decl.(type) {
		case *ast.FuncDecl:
			if _, exists := info.funcs[d.Name.Name]; exists {
				continue
			}
			var lines []string
			if d.Doc != nil {
				lines = commentLines(d.Doc)
			}
			info.funcs[d.Name.Name] = docEntry{lines: lines, body: d.Body}
		case *ast.GenDecl:
			switch d.Tok {
			case token.TYPE:
				for _, spec := range d.Specs {
					if typeSpec, ok := spec.(*ast.TypeSpec); ok {
						collectTypeDecl(info, d, typeSpec)
					}
				}
			case token.CONST:
				collectEnumConsts(info, d)
				for _, spec := range d.Specs {
					vs, ok := spec.(*ast.ValueSpec)
					if !ok {
						continue
					}
					for i, ident := range vs.Names {
						if i >= len(vs.Values) {
							continue
						}
						if lit, ok := vs.Values[i].(*ast.BasicLit); ok && lit.Kind == token.STRING {
							if value, err := strconv.Unquote(lit.Value); err == nil {
								info.consts[ident.Name] = value
							}
						}
					}
				}
			}
		}
	}
}

func commentLines(group *ast.CommentGroup) []string {
	var out []string
	for _, comment := range group.List {
		text := strings.TrimPrefix(comment.Text, "//")
		out = append(out, strings.TrimPrefix(text, " "))
	}
	return out
}

func collectRoutes(root string, packages map[string]*packageInfo) ([]Route, error) {
	fset := token.NewFileSet()
	var routes []Route
	seen := map[string]bool{}

	for _, dir := range routeDirs {
		entries, err := os.ReadDir(filepath.Join(root, dir))
		if err != nil {
			return nil, err
		}
		for _, entry := range entries {
			name := entry.Name()
			if entry.IsDir() || !strings.HasSuffix(name, ".go") || strings.HasSuffix(name, "_test.go") {
				continue
			}
			path := filepath.Join(root, dir, name)
			file, err := parser.ParseFile(fset, path, nil, parser.ParseComments)
			if err != nil {
				return nil, fmt.Errorf("parse %s: %w", path, err)
			}
			info := packages[file.Name.Name]
			if info == nil {
				return nil, fmt.Errorf("%s: package %s is not indexed", path, file.Name.Name)
			}
			if err := collectFileRoutes(fset, file, info, packages, &routes, seen); err != nil {
				return nil, fmt.Errorf("%s: %w", name, err)
			}
		}
	}
	return routes, nil
}

func collectFileRoutes(fset *token.FileSet, file *ast.File, info *packageInfo, packages map[string]*packageInfo, routes *[]Route, seen map[string]bool) error {
	var firstErr error
	// Echo groups keep a path prefix. Track the aliases declared in this file so
	// `api := e.Group("/api/v1"); api.GET(...)` is documented like a direct
	// registration. "e" is the implicit root group.
	groups := map[string]string{"e": ""}
	ast.Inspect(file, func(node ast.Node) bool {
		if firstErr != nil {
			return false
		}
		if assign, ok := node.(*ast.AssignStmt); ok {
			collectGroupAssignment(assign, groups, info)
			return true
		}
		call, ok := node.(*ast.CallExpr)
		if !ok {
			return true
		}
		selector, ok := call.Fun.(*ast.SelectorExpr)
		if !ok {
			return true
		}
		recv, ok := selector.X.(*ast.Ident)
		if !ok || !httpMethods[selector.Sel.Name] || len(call.Args) < 2 {
			return true
		}
		prefix, isGroup := groups[recv.Name]
		if !isGroup {
			return true
		}
		routePath, err := stringValue(call.Args[0], info)
		if err != nil {
			return true
		}
		path := joinRoutePath(prefix, routePath)
		if !inScope(path) {
			return true
		}
		method := selector.Sel.Name
		if routeAliases[method+" "+path] {
			return true
		}
		if seen[method+" "+path] {
			firstErr = fmt.Errorf("duplicate route %s %s", method, path)
			return false
		}
		seen[method+" "+path] = true

		pkgName, funcName, err := handlerRef(call.Args[1], info.name, packages)
		if err != nil {
			firstErr = fmt.Errorf("%s %s: %w", method, path, err)
			return false
		}
		handler := packages[pkgName]
		if handler == nil {
			firstErr = fmt.Errorf("%s %s: package %s is not indexed", method, path, pkgName)
			return false
		}
		doc, ok := handler.funcs[funcName]
		if !ok {
			firstErr = fmt.Errorf("%s %s: handler %s.%s not found", method, path, pkgName, funcName)
			return false
		}
		summary, request, response, notes, paramsRaw, alternatesRaw, deprecated, err := parseDoc(doc.lines)
		if err != nil {
			firstErr = fmt.Errorf("%s %s (%s): %w", method, path, funcName, err)
			return false
		}
		if hasDeprecatedComment(fset, file, call) {
			deprecated = true
		}

		responseExpr, responseKind := parseResponse(response)
		if responseKind == "raw" && strings.HasPrefix(path, "/stream/") {
			responseKind = "stream"
		}
		alternates, err := parseResponseAlts(alternatesRaw, responseContentType(responseKind))
		if err != nil {
			firstErr = fmt.Errorf("%s %s (%s): %w", method, path, funcName, err)
			return false
		}
		requestExpr, requestDesc := parseRequest(request)
		inferredBody, queryNames, multipart, status, errorStatus := inspectHandler(doc.body)
		if inferredBody != nil && inferredBody.kind != exprAny {
			requestExpr = inferredBody
			requestDesc = ""
		}
		if strings.HasPrefix(strings.ToLower(request), "multipart") {
			multipart = true
		}
		// GET and DELETE comments often describe query parameters in prose;
		// that is not a JSON body. Only keep a body when the handler actually
		// binds one or the endpoint is a multipart upload.
		if (method == "GET" || method == "DELETE") && inferredBody == nil && !multipart {
			requestExpr = nil
		}

		params := parseParams(paramsRaw)
		known := map[string]bool{}
		for _, param := range params {
			known[param.in+" "+param.name] = true
		}
		for _, name := range queryNames {
			if !known["query "+name] {
				known["query "+name] = true
				params = append(params, paramSpec{name: name, in: "query", typ: "string"})
			}
		}

		*routes = append(*routes, Route{
			Method:       method,
			Path:         path,
			Summary:      summary,
			Pkg:          pkgName,
			Request:      requestExpr,
			RequestRaw:   request,
			RequestDesc:  requestDesc,
			Response:     responseExpr,
			ResponseRaw:  response,
			ResponseKind: responseKind,
			Alternates:   alternates,
			Params:       params,
			Notes:        notes,
			Deprecated:   deprecated,
			Multipart:    multipart,
			Status:       status,
			ErrorStatus:  errorStatus,
		})
		return true
	})
	return firstErr
}

// inspectHandler infers the JSON body type from c.Bind(&x), query parameters
// from c.QueryParam("..."), multipart uploads from FormFile/MultipartReader and
// the response status codes from the http.Status* constants in the handler.
func inspectHandler(body *ast.BlockStmt) (bodyExpr *schemaExpr, query []string, multipart bool, status int, errorStatus []int) {
	if body == nil {
		return nil, nil, false, 0, nil
	}
	localTypes := map[string]ast.Expr{}
	ast.Inspect(body, func(node ast.Node) bool {
		if spec, ok := node.(*ast.TypeSpec); ok {
			localTypes[spec.Name.Name] = spec.Type
		}
		return true
	})

	variables := map[string]ast.Expr{}
	ast.Inspect(body, func(node ast.Node) bool {
		switch n := node.(type) {
		case *ast.DeclStmt:
			decl, ok := n.Decl.(*ast.GenDecl)
			if !ok || decl.Tok != token.VAR {
				return true
			}
			for _, spec := range decl.Specs {
				valueSpec, ok := spec.(*ast.ValueSpec)
				if !ok || valueSpec.Type == nil {
					continue
				}
				for _, name := range valueSpec.Names {
					variables[name.Name] = resolveLocalType(valueSpec.Type, localTypes)
				}
			}
		case *ast.AssignStmt:
			if n.Tok != token.DEFINE || len(n.Lhs) != 1 || len(n.Rhs) != 1 {
				return true
			}
			ident, ok := n.Lhs[0].(*ast.Ident)
			if !ok {
				return true
			}
			if literal, ok := n.Rhs[0].(*ast.CompositeLit); ok && literal.Type != nil {
				variables[ident.Name] = resolveLocalType(literal.Type, localTypes)
			}
		}
		return true
	})

	seenQuery := map[string]bool{}
	seenError := map[string]int{}
	ast.Inspect(body, func(node ast.Node) bool {
		call, ok := node.(*ast.CallExpr)
		if !ok {
			return true
		}
		selector, ok := call.Fun.(*ast.SelectorExpr)
		if !ok {
			return true
		}
		switch selector.Sel.Name {
		case "Bind", "ShouldBind", "BindBody":
			if len(call.Args) != 1 {
				return true
			}
			unary, ok := call.Args[0].(*ast.UnaryExpr)
			if !ok {
				return true
			}
			ident, ok := unary.X.(*ast.Ident)
			if !ok {
				return true
			}
			if typ, ok := variables[ident.Name]; ok {
				bodyExpr = astTypeToExprWithLocals(typ, "", localTypes)
			}
		case "QueryParam", "QueryParams":
			if len(call.Args) != 1 {
				return true
			}
			literal, ok := call.Args[0].(*ast.BasicLit)
			if !ok || literal.Kind != token.STRING {
				return true
			}
			name, err := strconv.Unquote(literal.Value)
			if err != nil || name == "" || seenQuery[name] {
				return true
			}
			seenQuery[name] = true
			query = append(query, name)
		case "FormFile", "MultipartReader":
			multipart = true
		}
		return true
	})

	ast.Inspect(body, func(node ast.Node) bool {
		selector, ok := node.(*ast.SelectorExpr)
		if !ok {
			return true
		}
		ident, ok := selector.X.(*ast.Ident)
		if !ok || ident.Name != "http" {
			return true
		}
		code, ok := httpStatusCodes[selector.Sel.Name]
		if !ok {
			return true
		}
		if code >= 200 && code < 300 {
			if status == 0 || code < status {
				status = code
			}
			return true
		}
		if code >= 400 {
			seenError[selector.Sel.Name] = code
		}
		return true
	})
	for _, code := range seenError {
		errorStatus = append(errorStatus, code)
	}
	sort.Ints(errorStatus)
	return bodyExpr, query, multipart, status, errorStatus
}

func resolveLocalType(expr ast.Expr, localTypes map[string]ast.Expr) ast.Expr {
	for i := 0; i < 32; i++ {
		ident, ok := expr.(*ast.Ident)
		if !ok {
			return expr
		}
		next, ok := localTypes[ident.Name]
		if !ok {
			return expr
		}
		expr = next
	}
	return expr
}

var httpStatusCodes = map[string]int{
	"StatusOK":                  200,
	"StatusCreated":             201,
	"StatusAccepted":            202,
	"StatusNoContent":           204,
	"StatusBadRequest":          400,
	"StatusUnauthorized":        401,
	"StatusForbidden":           403,
	"StatusNotFound":            404,
	"StatusConflict":            409,
	"StatusInternalServerError": 500,
	"StatusBadGateway":          502,
	"StatusServiceUnavailable":  503,
}

func inScope(path string) bool {
	return path == "/openapi.json" ||
		strings.HasPrefix(path, "/api/") ||
		strings.HasPrefix(path, "/stream/")
}

// routeAliases stay registered for compatibility but are deliberately left out
// of the generated reference so old locations do not reappear as endpoints.
// Keep these patterns in sync with webserver/route_paths.go.
var routeAliases = map[string]bool{
	"GET /api/v1/openapi.json": true,

	"POST /api/v1/devices/:device_id/actions/press_key":  true,
	"POST /api/v1/devices/:device_id/actions/input_text": true,
	"POST /api/v1/devices/:device_id/actions/clear_text": true,
	"POST /api/v1/devices/:device_id/actions/open_url":   true,
	"POST /api/v1/ui/xpath_query":                        true,
	"PUT /api/v1/me/nickname":                            true,
	"POST /api/v1/cluster/slaves/:slave_id/rotate-token": true,
}

// IsRouteAlias reports whether a registered route is a compatibility alias
// that is deliberately hidden from the generated API reference.
func IsRouteAlias(method, path string) bool {
	return routeAliases[method+" "+path]
}

// collectGroupAssignment records `name := receiver.Group("prefix")`.
func collectGroupAssignment(assign *ast.AssignStmt, groups map[string]string, info *packageInfo) {
	if assign.Tok != token.DEFINE && assign.Tok != token.ASSIGN {
		return
	}
	if len(assign.Lhs) != 1 || len(assign.Rhs) != 1 {
		return
	}
	lhs, ok := assign.Lhs[0].(*ast.Ident)
	if !ok {
		return
	}
	call, ok := assign.Rhs[0].(*ast.CallExpr)
	if !ok {
		return
	}
	selector, ok := call.Fun.(*ast.SelectorExpr)
	if !ok || selector.Sel.Name != "Group" || len(call.Args) != 1 {
		return
	}
	recv, ok := selector.X.(*ast.Ident)
	if !ok {
		return
	}
	prefix, ok := groups[recv.Name]
	if !ok {
		return
	}
	groupPath, err := stringValue(call.Args[0], info)
	if err != nil {
		return
	}
	groups[lhs.Name] = joinRoutePath(prefix, groupPath)
}

func joinRoutePath(prefix, path string) string {
	switch {
	case prefix == "":
		return path
	case path == "":
		return prefix
	}
	return strings.TrimSuffix(prefix, "/") + "/" + strings.TrimPrefix(path, "/")
}

func stringValue(expr ast.Expr, info *packageInfo) (string, error) {
	switch e := expr.(type) {
	case *ast.BasicLit:
		if e.Kind != token.STRING {
			return "", fmt.Errorf("route path is not a string literal")
		}
		return strconv.Unquote(e.Value)
	case *ast.Ident:
		if value, ok := info.consts[e.Name]; ok {
			return value, nil
		}
		return "", fmt.Errorf("unknown route path constant %s", e.Name)
	}
	return "", fmt.Errorf("unsupported route path expression")
}

// handlerRef resolves the second route argument to a package and function name.
// It understands `handler`, `handler()`, `device.Handler`, `m.method()` and
// package-qualified call results.
func handlerRef(expr ast.Expr, currentPkg string, packages map[string]*packageInfo) (string, string, error) {
	switch e := expr.(type) {
	case *ast.Ident:
		return currentPkg, e.Name, nil
	case *ast.CallExpr:
		return handlerRef(e.Fun, currentPkg, packages)
	case *ast.ParenExpr:
		return handlerRef(e.X, currentPkg, packages)
	case *ast.SelectorExpr:
		name := e.Sel.Name
		if ident, ok := e.X.(*ast.Ident); ok {
			if _, known := packages[ident.Name]; known {
				return ident.Name, name, nil
			}
		}
		// A lowercase receiver such as `m` in cluster/master.go: the method is
		// declared in the route file's own package.
		return currentPkg, name, nil
	}
	return "", "", fmt.Errorf("unsupported handler expression %T", expr)
}

func parseDoc(lines []string) (summary, request, response, notes, params string, alternates []string, deprecated bool, err error) {
	var summaryParts, noteParts []string
	current := ""
	join := func(base, text string) string {
		if base == "" {
			return text
		}
		return base + " " + text
	}
	for _, line := range lines {
		text := strings.TrimSpace(line)
		if text == "" {
			// A blank line after Response: starts the behaviour-notes paragraph;
			// before that it is just spacing inside the current field.
			if current == "response" || current == "alternate" {
				current = "responseBlank"
			}
			continue
		}
		switch {
		case strings.HasPrefix(text, "Request:"):
			request = strings.TrimSpace(strings.TrimPrefix(text, "Request:"))
			current = "request"
		case strings.HasPrefix(text, "Response:"):
			response = strings.TrimSpace(strings.TrimPrefix(text, "Response:"))
			current = "response"
		case strings.HasPrefix(text, "ResponseAlt:"):
			alternates = append(alternates, strings.TrimSpace(strings.TrimPrefix(text, "ResponseAlt:")))
			current = "alternate"
		case strings.HasPrefix(text, "Params:"):
			params = strings.TrimSpace(strings.TrimPrefix(text, "Params:"))
			current = "params"
		case strings.HasPrefix(text, "Deprecated:"):
			deprecated = true
			current = ""
		default:
			switch current {
			case "request":
				request = join(request, text)
			case "response":
				response = join(response, text)
			case "alternate":
				last := len(alternates) - 1
				alternates[last] = join(alternates[last], text)
			case "responseBlank":
				current = "notes"
				noteParts = append(noteParts, text)
			case "notes":
				noteParts = append(noteParts, text)
			case "params":
				params = join(params, text)
			case "summary":
				summaryParts = append(summaryParts, text)
			default:
				current = "summary"
				summaryParts = append(summaryParts, text)
			}
		}
	}
	summary = strings.Join(summaryParts, " ")
	notes = strings.Join(noteParts, " ")
	if summary == "" {
		return "", "", "", "", "", nil, false, fmt.Errorf("missing summary line")
	}
	if request == "" {
		return "", "", "", "", "", nil, false, fmt.Errorf("missing `Request:` comment line")
	}
	if response == "" {
		return "", "", "", "", "", nil, false, fmt.Errorf("missing `Response:` comment line")
	}
	return summary, request, response, notes, params, alternates, deprecated, nil
}

// hasDeprecatedComment reports whether a `// Deprecated: ...` comment sits on
// the line directly above the route registration.
func hasDeprecatedComment(fset *token.FileSet, file *ast.File, call *ast.CallExpr) bool {
	line := fset.Position(call.Pos()).Line
	for _, group := range file.Comments {
		if fset.Position(group.End()).Line != line-1 {
			continue
		}
		for _, comment := range group.List {
			if strings.HasPrefix(strings.TrimSpace(strings.TrimPrefix(comment.Text, "//")), "Deprecated:") {
				return true
			}
		}
	}
	return false
}
