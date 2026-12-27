package check

import (
	"fmt"
	"go/ast"
	"go/constant"
	"go/token"
	"go/types"
	"maps"
	"path/filepath"
	"slices"
	"strings"

	"github.com/techsavvyash/groot/backends/go/declarations"
	"github.com/techsavvyash/groot/backends/go/source"
	"github.com/techsavvyash/groot/runtimes/go/transport"
	"golang.org/x/tools/go/packages"
	"golang.org/x/tools/go/types/typeutil"
)

const (
	humaPath = "github.com/danielgtaylor/huma/v2"
	mcpPath  = "github.com/modelcontextprotocol/go-sdk/mcp"
)

type registration struct {
	service     string
	host        types.Object
	rule, value string
}

// The generated injector passes the same API and server to each feature's
// registration functions. Treat a single host parameter as that shared host.
// Keep local variables and multiple explicit hosts distinct.
func hostKey(sig *types.Signature, host types.Object) types.Object {
	if sig != nil {
		count := 0
		found := false
		for param := range sig.Params().Variables() {
			if types.Identical(param.Type(), host.Type()) {
				count++
				found = found || param == host
			}
		}
		if found && count == 1 {
			return nil
		}
	}
	return host
}

func stringValue(info *types.Info, expr ast.Expr) string {
	if v := info.Types[expr].Value; v != nil && v.Kind() == constant.String {
		return constant.StringVal(v)
	}
	return ""
}

// Only evaluate inline descriptors and compile-time strings. Variables,
// callbacks and computed descriptors can change before registration.
func descriptor(info *types.Info, expr ast.Expr) map[string]string {
	expr = ast.Unparen(expr)
	if ref, ok := expr.(*ast.UnaryExpr); ok && ref.Op == token.AND {
		expr = ast.Unparen(ref.X)
	}
	lit, ok := expr.(*ast.CompositeLit)
	if !ok {
		return nil
	}
	fields := map[string]string{}
	for _, elem := range lit.Elts {
		if pair, ok := elem.(*ast.KeyValueExpr); ok {
			if key, ok := pair.Key.(*ast.Ident); ok {
				fields[key.Name] = stringValue(info, pair.Value)
			}
		}
	}
	return fields
}

func registrations(root string, graph map[string]pkg, src declarations.SourceReader) ([]Diagnostic, error) {
	app, err := src.ReadApplication(root)
	if err != nil {
		return nil, err
	}
	services := map[string]string{}
	for path, p := range graph {
		if p.layer().name != "adapters/inbound" || (!app.Explicit && !(slices.Contains(p.Imports, humaPath) || slices.Contains(p.Imports, mcpPath))) {
			continue
		}
		services[path] = path[:strings.LastIndex(path, "/internal/")]
	}
	if len(services) == 0 {
		return nil, nil
	}
	pkgs, err := src.Load(root, slices.Sorted(maps.Keys(services))...)
	if err != nil {
		return nil, err
	}
	slices.SortFunc(pkgs, func(a, b *packages.Package) int { return strings.Compare(a.PkgPath, b.PkgPath) })
	var reachable map[*ast.CallExpr]bool
	var protected map[*ast.CallExpr][]string
	if app.Explicit {
		modules, err := src.Read(root)
		if err != nil {
			return nil, err
		}
		reachable = declarations.ReachableCalls(pkgs, modules)
		if app.ProtectedAccess {
			protected = accessRequirements(pkgs, modules)
		}
	}
	var result []Diagnostic
	seen := map[registration]string{}
	for _, p := range pkgs {
		if len(p.Errors) > 0 {
			return nil, fmt.Errorf("checking registrations in %s: %s; check go.mod and run go mod tidy", p.PkgPath, p.Errors[0])
		}
		if err := source.Ready(p); err != nil {
			return nil, err
		}
		if app.ProtectedAccess {
			for _, file := range p.Syntax {
				for node := range ast.Preorder(file) {
					call, ok := node.(*ast.CallExpr)
					if !ok {
						continue
					}
					if required, exists := protected[call]; exists {
						if diagnostic := checkRegistrationAccess(root, p, call, required); diagnostic != nil {
							result = append(result, *diagnostic)
						}
					}
				}
			}
		}
		visitRegistrations(p, func(call *ast.CallExpr, pos token.Position, host types.Object, rule, kind, value string) {
			key := registration{services[p.PkgPath], host, rule, value}
			file, err := filepath.Rel(root, pos.Filename)
			if err != nil {
				file = pos.Filename
			}
			file = filepath.ToSlash(file)
			if app.Explicit && !reachable[call] {
				if rule != "GRT302" {
					result = append(result, Diagnostic{Rule: "GRT304", File: file, Line: pos.Line, Column: pos.Column,
						Remediation: "Declare the registration in its module's groot.HTTP or groot.MCP list."})
				}
				return
			}
			if value == "" {
				return
			}
			if rule == "GRT302" {
				_, address, _ := strings.Cut(value, " ")
				if transport.ReservedPath(address) {
					result = append(result, Diagnostic{Rule: "GRT306", File: file, Line: pos.Line, Column: pos.Column, Remediation: "Choose a business route outside the reserved management paths."})
					return
				}
			}
			first, duplicate := seen[key]
			if !duplicate {
				seen[key] = fmt.Sprintf("%s:%d:%d", file, pos.Line, pos.Column)
				return
			}
			result = append(result, Diagnostic{
				Rule: rule, File: file, Line: pos.Line, Column: pos.Column,
				Chain:       []string{"duplicate " + kind, value},
				Remediation: fmt.Sprintf("Choose a unique %s. First registered at %s.", kind, first),
			})
		})
	}
	return result, nil
}

func visitRegistrations(p *packages.Package, visit func(*ast.CallExpr, token.Position, types.Object, string, string, string)) {
	for _, file := range p.Syntax {
		for _, decl := range file.Decls {
			fn, ok := decl.(*ast.FuncDecl)
			if !ok || fn.Body == nil {
				continue
			}
			sig, _ := p.TypesInfo.Defs[fn.Name].Type().(*types.Signature)
			for n := range ast.Preorder(fn.Body) {
				if call, ok := n.(*ast.CallExpr); ok {
					inspectRegistration(p.TypesInfo, call, func(host types.Object, rule, kind, value string) {
						visit(call, p.Fset.PositionFor(call.Pos(), false), hostKey(sig, host), rule, kind, value)
					})
				}
			}
		}
	}
}

func inspectRegistration(info *types.Info, call *ast.CallExpr, emit func(types.Object, string, string, string)) {
	fn := typeutil.StaticCallee(info, call)
	if fn == nil || fn.Pkg() == nil || len(call.Args) < 2 {
		return
	}
	host, desc := call.Args[0], call.Args[1]
	if fn.Signature().Recv() != nil {
		sel, ok := call.Fun.(*ast.SelectorExpr)
		if !ok || info.Selections[sel] == nil || info.Selections[sel].Kind() != types.MethodVal {
			return
		}
		host, desc = sel.X, call.Args[0]
	}
	id, ok := ast.Unparen(host).(*ast.Ident)
	if !ok || info.Uses[id] == nil {
		return
	}
	obj := info.Uses[id]
	switch fn.Pkg().Path() {
	case mcpPath:
		if fn.Name() == "AddTool" {
			emit(obj, "GRT303", "MCP tool name", descriptor(info, desc)["Name"])
		}
	case humaPath:
		var method, path string
		switch fn.Name() {
		case "Register":
			fields := descriptor(info, desc)
			emit(obj, "GRT301", "operation ID", fields["OperationID"])
			method, path = fields["Method"], fields["Path"]
		case "Get", "Head", "Put", "Post", "Patch", "Delete":
			if len(call.Args) != 3 {
				return
			}
			method, path = strings.ToUpper(fn.Name()), stringValue(info, desc)
		}
		if method != "" && path != "" {
			emit(obj, "GRT302", "HTTP route", method+" "+path)
		}
	}
}
