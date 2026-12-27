package model

import (
	"fmt"
	"go/ast"
	"go/constant"
	"go/token"
	"go/types"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"unicode"

	"github.com/techsavvyash/groot/backends/go/declarations"
	"github.com/techsavvyash/groot/internal/project"
	"golang.org/x/tools/go/packages"
	"golang.org/x/tools/go/types/typeutil"
)

const (
	operationIdentityKey = "groot.dev/operationId"
	humaPackage          = "github.com/danielgtaylor/huma/v2"
	mcpPackage           = "github.com/modelcontextprotocol/go-sdk/mcp"
)

func (r *reader) hosts() {
	profile, err := project.Load(r.root)
	if err != nil {
		r.incomplete["hosts"] = true
	}
	for _, transport := range []struct {
		name    string
		enabled bool
	}{{"http", profile.Transports.HTTP.Enabled}, {"mcp", profile.Transports.MCP.Enabled}} {
		if r.app.Explicit && !slices.Contains(r.app.Hosts, transport.name) {
			continue
		}
		entity := row{"id": "host:" + transport.name, "transport": transport.name, "enabled": transport.enabled, "evidence": "declared"}
		if transport.name == "http" {
			entity["health"] = []string{"/healthz"}
			entity["graceMs"] = 10000
		}
		r.rows["hosts"] = append(r.rows["hosts"], entity)
	}
	for _, name := range r.app.Hosts {
		if name == "http" || name == "mcp" {
			continue
		}
		r.rows["hosts"] = append(r.rows["hosts"], row{"id": "host:" + name, "transport": name, "enabled": true, "evidence": "declared"})
		r.incomplete["routes"] = true
	}

}

func (r *reader) discoverTransports(pkg *packages.Package, profile *project.Transports) {
	module, _ := featureOf(pkg.PkgPath)
	if module == "" || !strings.Contains(pkg.PkgPath, "/adapters/inbound/") {
		return
	}
	var named *ast.FuncDecl
	for _, file := range pkg.Syntax {
		for _, top := range file.Decls {
			named, _ = top.(*ast.FuncDecl)
			ast.Inspect(top, func(node ast.Node) bool {
				call, ok := node.(*ast.CallExpr)
				if !ok || (r.app.Explicit && !r.reachable[call]) {
					return true
				}
				callee := typeutil.StaticCallee(pkg.TypesInfo, call)
				if callee == nil || callee.Pkg() == nil {
					return true
				}
				switch callee.Pkg().Path() {
				case humaPackage:
					if profile == nil || profile.HTTP.Enabled {
						r.route(pkg, module, named, call, callee.Name())
					}
				case mcpPackage:
					if callee.Name() == "AddTool" && (profile == nil || profile.MCP.Enabled) {
						r.tool(pkg, module, named, call)
					}
				}
				return true
			})
		}
	}
}

var canonicalOperationID = regexp.MustCompile(`^operation:[A-Za-z0-9_][A-Za-z0-9_.-]*(/[A-Za-z0-9_][A-Za-z0-9_.-]*)+$`)

type registration struct {
	explicitID, description string
	method                  string
	expression              row
	status                  int64
	callback                ast.Expr
	metadata                ast.Expr
}

func (r *reader) route(pkg *packages.Package, module string, owner *ast.FuncDecl, call *ast.CallExpr, name string) {
	registered := registration{}
	switch name {
	case "Register":
		if len(call.Args) < 3 {
			return
		}
		registered.metadata, registered.callback = call.Args[1], call.Args[2]
		registered.method = literalString(pkg, r.field(pkg, registered.metadata, "Method"))
		registered.explicitID = literalString(pkg, r.field(pkg, registered.metadata, "OperationID"))
		registered.description = literalString(pkg, r.field(pkg, registered.metadata, "Description"))
		registered.status = literalInt(pkg, r.field(pkg, registered.metadata, "DefaultStatus"))
		registered.expression = r.expression(pkg, r.field(pkg, registered.metadata, "Path"))
	case "Get", "Put", "Post", "Patch", "Delete", "Head", "Options", "Trace", "Connect":
		if len(call.Args) < 3 {
			return
		}
		registered.method = strings.ToUpper(name)
		registered.expression = r.expression(pkg, call.Args[1])
		registered.callback = call.Args[2]
	default:
		return
	}
	switch registered.method {
	case "GET", "PUT", "POST", "PATCH", "DELETE", "HEAD", "OPTIONS", "TRACE", "CONNECT":
	default:
		r.incomplete["routes"] = true
		r.diagnostic("GRT401", "warning", "HTTP method is not statically available", "", r.source(pkg, call.Pos()))
		return
	}
	r.register(pkg, module, "http", owner, call, registered)
}

func (r *reader) tool(pkg *packages.Package, module string, owner *ast.FuncDecl, call *ast.CallExpr) {
	index := 1
	if len(call.Args) == 2 {
		index = 0
	}
	if len(call.Args) <= index+1 {
		return
	}
	options := call.Args[index]
	name := r.field(pkg, options, "Name")
	registered := registration{
		explicitID: literalString(pkg, name), expression: r.expression(pkg, name),
		description: literalString(pkg, r.field(pkg, options, "Description")), callback: call.Args[index+1], metadata: options,
	}
	r.register(pkg, module, "mcp", owner, call, registered)
}

func (r *reader) register(pkg *packages.Package, module, transport string, owner *ast.FuncDecl, call *ast.CallExpr, registered registration) {
	r.module(module, nil, false)
	source := r.source(pkg, call.Pos())
	canonical, err := r.registrationIdentity(pkg, module, transport, registered)
	if err != nil {
		if source != nil {
			err = fmt.Errorf("%s:%d:%d: %w", source["file"], source["line"], source["column"], err)
		}
		r.contractErrors = append(r.contractErrors, err)
		return
	}
	ports := r.handlerPorts(pkg, owner, registered.callback)
	slug := strings.TrimPrefix(canonical, "operation:"+module+"/")
	if slug == "" {
		slug = r.operationSlug(module, owner, registered.explicitID, registered.expression, ports)
	}
	operationID := "operation:" + module + "/" + slug
	op := r.operations[operationID]
	if op == nil {
		op = row{
			"id": operationID, "moduleId": "module:" + module, "kind": "operation",
			"portIds": ports, "evidence": "inferred",
		}
		setSource(op, source)
		r.operations[operationID] = op
		r.rows["operations"] = append(r.rows["operations"], op)
	} else {
		prior := append(slices.Clone(op["portIds"].([]string)), ports...)
		slices.Sort(prior)
		op["portIds"] = slices.Compact(prior)
	}
	section, prefix := "routes", "route:"
	if transport == "mcp" {
		section, prefix = "tools", "tool:"
	}
	id := prefix + module + "/" + slug
	for index := 2; slices.ContainsFunc(r.rows[section], func(entity row) bool { return entity["id"] == id }); index++ {
		id = prefix + module + "/" + slug + "/" + strconv.Itoa(index)
	}
	entity := row{
		"id": id, "moduleId": "module:" + module, "operationId": operationID, "hostId": "host:" + transport,
		"evidence": "native",
	}
	setSource(entity, source)
	if owner != nil {
		entity["handler"] = pkg.PkgPath + "." + owner.Name.Name
	}
	if registered.description != "" {
		entity["description"] = registered.description
	}
	key := "path"
	if transport == "http" {
		entity["method"] = registered.method
		if registered.status >= 100 && registered.status <= 599 {
			entity["status"] = registered.status
		}
	} else {
		key = "name"
		annotations := r.field(pkg, registered.metadata, "Annotations")
		if value := literal(pkg, r.field(pkg, annotations, "ReadOnlyHint")); value != nil && value.Kind() == constant.Bool {
			entity["readOnly"] = constant.BoolVal(value)
		}
	}
	entity[key] = registered.expression
	if expressionIncomplete(registered.expression) {
		r.incomplete[section] = true
		r.diagnostic("GRT402", "warning", "transport registration expression could not be resolved statically", id, source)
	}
	r.diagnoseDuplicate(section, key, entity, source)
	r.transportTypes(pkg, module, transport, registered, entity)
	r.operationFaults(pkg, transport, registered, entity, op)
	for _, port := range ports {
		r.requirement(id, port, 1, source)
	}
	r.rows[section] = append(r.rows[section], entity)
}

func (r *reader) registrationIdentity(pkg *packages.Package, module, transport string, registered registration) (string, error) {
	field := "Metadata"
	if transport == "mcp" {
		field = "Meta"
	}
	metadata := r.field(pkg, registered.metadata, field)
	var canonical string
	if metadata != nil {
		switch value := ast.Unparen(metadata).(type) {
		case *ast.Ident:
			if pkg.TypesInfo.Uses[value] != types.Universe.Lookup("nil") {
				return "", fmt.Errorf("transport operation metadata must be a literal map")
			}
		case *ast.CompositeLit:
			seen := false
			for _, entry := range value.Elts {
				pair, ok := entry.(*ast.KeyValueExpr)
				if !ok || literalString(pkg, pair.Key) == "" {
					return "", fmt.Errorf("transport operation metadata must use nonempty constant string keys")
				}
				if literalString(pkg, pair.Key) != operationIdentityKey {
					continue
				}
				if seen {
					return "", fmt.Errorf("transport registration declares multiple operation identities")
				}
				seen = true
				canonical = literalString(pkg, pair.Value)
				if canonical == "" {
					return "", fmt.Errorf("transport operation identity must be a nonempty constant string")
				}
			}
		default:
			return "", fmt.Errorf("transport operation metadata must be a literal map")
		}
	}
	if transport == "http" {
		if strings.HasPrefix(registered.explicitID, "operation:") {
			if canonical != "" && canonical != registered.explicitID {
				return "", fmt.Errorf("explicit HTTP operation identity conflicts with transport metadata")
			}
			canonical = registered.explicitID
		} else if canonical == "" {
			id := r.field(pkg, registered.metadata, "OperationID")
			if id != nil && literal(pkg, id) == nil {
				return "", fmt.Errorf("dynamic HTTP operation ID requires a canonical transport operation identity")
			}
		}
	}
	if canonical != "" && (len(canonical) > 160 || !canonicalOperationID.MatchString(canonical) || !strings.HasPrefix(canonical, "operation:"+module+"/")) {
		return "", fmt.Errorf("transport operation identity must be canonical and owned by the registering module")
	}
	return canonical, nil
}

func (r *reader) diagnoseDuplicate(section, key string, candidate row, source row) {
	getLiteral := func(entity row) string {
		value, ok := entity[key].(row)
		if !ok || value["kind"] != "literal" {
			return ""
		}
		text, _ := value["value"].(string)
		return text
	}
	value := getLiteral(candidate)
	if value == "" {
		return
	}
	for _, existing := range r.rows[section] {
		if candidate["method"] == existing["method"] && getLiteral(existing) == value {
			r.diagnostic("GRT403", "error", "duplicate native transport registration", candidate["id"].(string), source)
			return
		}
	}
}

func (r *reader) handlerPorts(pkg *packages.Package, owner *ast.FuncDecl, callback ast.Expr) []string {
	ports := make([]string, 0)
	add := func(t types.Type) {
		if contract, ok := types.Unalias(t).(*types.Named); ok && contract.Obj().Pkg() != nil && types.IsInterface(contract) {
			if id, _, direction := portID(contract.Obj().Pkg().Path(), contract.Obj().Name()); direction == "inbound" {
				r.port(contract.Obj().Pkg().Path(), contract.Obj().Name())
				ports = append(ports, id)
			}
		}
	}
	// References in the callback distinguish ports actually used from other
	// parameters made available to a shared controller registration function.
	visited := make(map[*types.Func]bool)
	var discover func(*packages.Package, ast.Node)
	discover = func(owner *packages.Package, body ast.Node) {
		ast.Inspect(body, func(node ast.Node) bool {
			switch used := node.(type) {
			case *ast.Ident:
				if object := owner.TypesInfo.Uses[used]; object != nil {
					add(object.Type())
				}
			case *ast.CallExpr:
				if callee := typeutil.StaticCallee(owner.TypesInfo, used); callee != nil {
					r.visitCallable(callee, visited, discover)
				}
			}
			return true
		})
	}
	if method, ok := symbolReference(pkg, callback).(*types.Func); ok {
		r.visitCallable(method, visited, discover)
	}
	discover(pkg, callback)
	if len(ports) == 0 && owner != nil {
		if function, ok := pkg.TypesInfo.Defs[owner.Name].(*types.Func); ok {
			params := function.Signature().Params()
			for index := 0; index < params.Len(); index++ {
				add(params.At(index).Type())
			}
		}
	}
	slices.Sort(ports)
	return slices.Compact(ports)
}

func (r *reader) operationSlug(module string, owner *ast.FuncDecl, explicit string, expression row, ports []string) string {
	if explicit != "" {
		explicit = strings.TrimPrefix(explicit, strings.ReplaceAll(module, "-", "_")+"_")
		return slugOf(explicit)
	}
	if len(ports) == 1 {
		parts := strings.Split(ports[0], "/")
		return slugOf(parts[len(parts)-1])
	}
	if value, ok := expression["value"].(string); ok && strings.HasPrefix(value, "/") {
		segments := strings.Split(strings.Trim(value, "/"), "/")
		for i := len(segments) - 1; i >= 0; i-- {
			if !strings.Contains(segments[i], "{") {
				return slugOf(segments[i])
			}
		}
	}
	if owner != nil {
		return slugOf(strings.TrimPrefix(owner.Name.Name, "Register"))
	}
	return "operation"
}

func slugOf(name string) string {
	var out strings.Builder
	var previous rune
	for _, char := range name {
		if unicode.IsUpper(char) && unicode.IsLower(previous) {
			out.WriteByte('-')
		}
		if char == '_' || char == '/' || char == '.' {
			out.WriteByte('-')
		} else {
			out.WriteRune(unicode.ToLower(char))
		}
		previous = char
	}
	return safeID(out.String())
}

func (r *reader) transportTypes(pkg *packages.Package, module, transport string, registration registration, entity row) {
	t := pkg.TypesInfo.TypeOf(registration.callback)
	if t == nil {
		r.incomplete["types"] = true
		return
	}
	signature, ok := t.Underlying().(*types.Signature)
	if !ok {
		r.incomplete["types"] = true
		return
	}
	input, output := 1, 0
	var inputOverride, outputOverride bool
	if transport == "mcp" {
		input, output = 2, 1
		inputOverride = r.mcpSchemaOverride(pkg, module, entity, registration.metadata, "input", "InputSchema")
		outputOverride = r.mcpSchemaOverride(pkg, module, entity, registration.metadata, "output", "OutputSchema")
	}
	if !inputOverride && signature.Params().Len() > input {
		typ := signature.Params().At(input).Type()
		if transport == "http" {
			if id := r.humaInput(module, typ); id != "" {
				entity["inputTypeId"] = id
			}
		} else if !standardControlType(typ) {
			entity["inputTypeId"] = r.describeType(module, "wire", typ)
		}
	}
	if !outputOverride && signature.Results().Len() > output+1 {
		typ := signature.Results().At(output).Type()
		space := "wire"
		if transport == "http" {
			typ = humaBodyType(typ)
			space = "huma"
		}
		if typ != nil && !standardControlType(typ) {
			entity["outputTypeId"] = r.describeType(module, space, typ)
		}
	}
}

func (r *reader) field(pkg *packages.Package, expr ast.Expr, field string) ast.Expr {
	expr = r.resolve(pkg, expr)
	if address, ok := expr.(*ast.UnaryExpr); ok && address.Op == token.AND {
		expr = r.resolve(pkg, address.X)
	}
	if literal, ok := expr.(*ast.CompositeLit); ok {
		for _, item := range literal.Elts {
			if assignment, ok := item.(*ast.KeyValueExpr); ok {
				if name, ok := assignment.Key.(*ast.Ident); ok && name.Name == field {
					return assignment.Value
				}
			}
		}
	}
	return nil
}

func (r *reader) resolve(pkg *packages.Package, expr ast.Expr) ast.Expr {
	seen := make(map[types.Object]bool)
	for {
		expr = ast.Unparen(expr)
		var object types.Object
		switch ref := expr.(type) {
		case *ast.Ident:
			object = pkg.TypesInfo.Uses[ref]
		case *ast.SelectorExpr:
			object = pkg.TypesInfo.Uses[ref.Sel]
		default:
			return expr
		}
		next := r.initializers[object]
		if next == nil || seen[object] || object.Pkg() != pkg.Types {
			return expr
		}
		seen[object] = true
		expr = next
	}
}

func literal(pkg *packages.Package, expr ast.Expr) constant.Value {
	return pkg.TypesInfo.Types[expr].Value
}

func literalString(pkg *packages.Package, expr ast.Expr) string {
	if value := literal(pkg, expr); value != nil && value.Kind() == constant.String {
		return constant.StringVal(value)
	}
	return ""
}

func literalInt(pkg *packages.Package, expr ast.Expr) int64 {
	if value := literal(pkg, expr); value != nil && value.Kind() == constant.Int {
		integer, _ := constant.Int64Val(value)
		return integer
	}
	return 0
}

func (r *reader) expression(pkg *packages.Package, expr ast.Expr) row {
	if value := literal(pkg, expr); value != nil {
		switch value.Kind() {
		case constant.String:
			return row{"kind": "literal", "value": constant.StringVal(value)}
		case constant.Bool:
			return row{"kind": "literal", "value": constant.BoolVal(value)}
		case constant.Int:
			if integer, ok := constant.Int64Val(value); ok {
				return row{"kind": "literal", "value": integer}
			}
		}
	}
	switch value := r.resolve(pkg, expr).(type) {
	case *ast.BinaryExpr:
		if value.Op == token.ADD && types.Identical(pkg.TypesInfo.TypeOf(value), types.Typ[types.String]) {
			parts := []row{}
			for _, part := range []row{r.expression(pkg, value.X), r.expression(pkg, value.Y)} {
				if part["kind"] == "concat" {
					parts = append(parts, part["parts"].([]row)...)
				} else {
					parts = append(parts, part)
				}
			}
			return row{"kind": "concat", "parts": parts}
		}
	case *ast.CallExpr:
		if method, ok := value.Fun.(*ast.SelectorExpr); ok && method.Sel.Name == "Get" {
			if target := pkg.TypesInfo.Selections[method]; target != nil {
				obj := target.Obj()
				if obj.Pkg() != nil && obj.Pkg().Path() == goRuntime+"/config" {
					if key, found := r.configKey(pkg, method.X); found {
						def := r.definitions[key]
						if def.Sensitive || def.Lifecycle != "startup" || def.Type != "string" {
							return row{"kind": "invalid", "reason": "transport paths and names require a non-sensitive startup string"}
						}
						return row{"kind": "config", "key": key}
					}
				}
			}
		}
	}
	return row{"kind": "unresolved", "reason": "expression is not a static native declaration"}
}

func (r *reader) configKey(pkg *packages.Package, expr ast.Expr) (string, bool) {
	var object types.Object
	switch ref := ast.Unparen(expr).(type) {
	case *ast.Ident:
		object = pkg.TypesInfo.Uses[ref]
	case *ast.SelectorExpr:
		object = pkg.TypesInfo.Uses[ref.Sel]
	}
	if object == nil || object.Pkg() == nil {
		return "", false
	}
	key := r.configBindings[declarations.ConfigBinding{Package: object.Pkg().Path(), Name: object.Name()}]
	return key, key != ""
}

func expressionIncomplete(value row) bool {
	switch value["kind"] {
	case "unresolved", "invalid":
		return true
	case "concat":
		return slices.ContainsFunc(value["parts"].([]row), expressionIncomplete)
	default:
		return false
	}
}
