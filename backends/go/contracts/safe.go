package contracts

import (
	"fmt"
	"go/ast"
	"go/token"
	"go/types"
	"maps"
	"net/url"
	"path/filepath"
	"regexp"
	"slices"
	"strings"

	gocheck "github.com/techsavvyash/groot/backends/go/analysis"
	"github.com/techsavvyash/groot/runtimes/go/transport"
	"golang.org/x/tools/go/packages"
	"golang.org/x/tools/go/types/typeutil"
)

func (r *analyzer) safePackage(pkg *packages.Package, checked map[string]bool) error {
	if checked[pkg.PkgPath] {
		return nil
	}
	checked[pkg.PkgPath] = true
	for _, file := range pkg.Syntax {
		for _, decl := range file.Decls {
			if fn, ok := decl.(*ast.FuncDecl); ok && fn.Recv == nil && fn.Name.Name == "init" {
				return r.fail(pkg, fn, "contract export cannot import a package with a custom initializer")
			}
		}
	}
	for _, initializer := range pkg.TypesInfo.InitOrder {
		var failure error
		ast.Inspect(initializer.Rhs, func(node ast.Node) bool {
			if failure != nil {
				return false
			}
			switch item := node.(type) {
			case *ast.FuncLit:
				return false
			case *ast.UnaryExpr:
				if item.Op == token.ARROW {
					failure = r.fail(pkg, item, "channel operations are unavailable during export initialization")
				}
			case *ast.CallExpr:
				callee := typeutil.StaticCallee(pkg.TypesInfo, item)
				if pkg.TypesInfo.Types[item.Fun].IsType() || pureBuiltin(pkg, item) {
					return true
				}
				if callee == nil || callee.Pkg() == nil || !safeInitializerCall(callee) {
					failure = r.fail(pkg, item, "contract export cannot execute package initialization calls")
				}
			}
			return failure == nil
		})
		if failure != nil {
			return failure
		}
	}
	for _, path := range slices.Sorted(maps.Keys(pkg.Imports)) {
		if imported := r.packages[path]; imported != nil {
			if err := r.safePackage(imported, checked); err != nil {
				return err
			}
		} else if !approvedImport(path) {
			return fmt.Errorf("%s: contract export cannot load dependency %s", pkg.PkgPath, path)
		}
	}
	return nil
}

func approvedImport(path string) bool {
	first, _, _ := strings.Cut(path, "/")
	if !strings.Contains(first, ".") {
		return true
	}
	for _, trusted := range []string{runtimePath, humaPath, strings.TrimSuffix(mcpPath, "/mcp"), "github.com/google/jsonschema-go"} {
		if path == trusted || strings.HasPrefix(path, trusted+"/") {
			return true
		}
	}
	return false
}

func safeInitializerCall(fn *types.Func) bool {
	path := fn.Pkg().Path()
	switch path {
	case "errors":
		return fn.Name() == "New"
	case runtimePath + "/fault":
		return fn.Name() == "Define"
	case runtimePath + "/config":
		return slices.Contains([]string{"Group", "Bool", "Int", "Int64", "Duration", "String", "Secret", "Enum", "Provider", "Values", "Aliases", "Default", "Required", "RequiredWhen", "Sensitive", "StartupOnly", "Reloadable", "Min", "Max", "Description"}, fn.Name())
	default:
		return false
	}
}

func pureBuiltin(pkg *packages.Package, call *ast.CallExpr) bool {
	id, ok := call.Fun.(*ast.Ident)
	if !ok {
		return false
	}
	fn, ok := pkg.TypesInfo.Uses[id].(*types.Builtin)
	return ok && slices.Contains([]string{"make", "new", "len", "cap"}, fn.Name())
}

func (r *analyzer) safeFunction(fn function, active map[*types.Func]bool) (int, error) {
	if active[fn.object] {
		return 0, r.fail(fn.pkg, fn.declaration, "recursive registration cannot be exported")
	}
	active[fn.object] = true
	defer delete(active, fn.object)
	count := 0
	var failure error
	ast.Inspect(fn.declaration.Body, func(node ast.Node) bool {
		if failure != nil {
			return false
		}
		if _, replaced := r.patches[node]; replaced {
			return false
		}
		switch item := node.(type) {
		case *ast.FuncLit:
			// The registered callback runs only when a client invokes the operation.
			return false
		case *ast.AssignStmt:
			for _, location := range item.Lhs {
				id, ok := location.(*ast.Ident)
				if !ok {
					failure = r.fail(fn.pkg, location, "registration cannot modify state through an address or field")
					break
				}
				if obj := fn.pkg.TypesInfo.Uses[id]; obj != nil && obj.Parent() == fn.pkg.Types.Scope() {
					failure = r.fail(fn.pkg, location, "registration cannot modify package state")
					break
				}
			}
		case *ast.GoStmt, *ast.DeferStmt, *ast.SendStmt, *ast.SelectStmt, *ast.ForStmt, *ast.RangeStmt, *ast.IfStmt, *ast.SwitchStmt, *ast.TypeSwitchStmt:
			failure = r.fail(fn.pkg, node, "dynamic or asynchronous registration cannot be exported")
		case *ast.UnaryExpr:
			if item.Op == token.ARROW {
				failure = r.fail(fn.pkg, item, "registration cannot receive from a channel")
			}
		case *ast.CallExpr:
			if fn.pkg.TypesInfo.Types[item.Fun].IsType() || pureBuiltin(fn.pkg, item) {
				return true
			}
			callee := typeutil.StaticCallee(fn.pkg.TypesInfo, item)
			if callee == nil || callee.Pkg() == nil {
				failure = r.fail(fn.pkg, item, "dynamic registration call cannot be exported")
				return false
			}
			if nested, exists := r.functions[callee.Origin()]; exists {
				added, err := r.safeFunction(nested, active)
				count += added
				failure = err
			} else {
				added, err := r.nativeRegistration(fn.pkg, item, callee)
				count += added
				failure = err
			}
		}
		return failure == nil
	})
	return count, failure
}

var parameterPattern = regexp.MustCompile(`\{[A-Za-z_][A-Za-z0-9_]*(\.\.\.)?\}`)
var toolNamePattern = regexp.MustCompile(`^[A-Za-z0-9_.-]{1,128}$`)

func resolvedRouteIdentity(path string) (string, bool) {
	if !strings.HasPrefix(path, "/") || strings.Contains(path, "//") || strings.ContainsAny(path, "?#\\") {
		return "", false
	}
	parts := strings.Split(path, "/")
	for i, part := range parts {
		if strings.ContainsAny(part, "{}") {
			if parameterPattern.FindString(part) != part {
				return "", false
			}
			if strings.HasSuffix(part, "...}") {
				if i != len(parts)-1 {
					return "", false
				}
				parts[i] = "{...}"
			} else {
				parts[i] = "{}"
			}
			continue
		}
		decoded, err := url.PathUnescape(part)
		if err != nil || decoded == "." || decoded == ".." || strings.ContainsAny(decoded, "/\\{}") ||
			strings.IndexFunc(decoded, func(r rune) bool { return r <= 32 || r == 127 }) >= 0 {
			return "", false
		}
		parts[i] = decoded
	}
	return strings.Join(parts, "/"), true
}

func (r *analyzer) nativeRegistration(pkg *packages.Package, call *ast.CallExpr, fn *types.Func) (int, error) {
	path := fn.Pkg().Path()
	rule := ""
	values := []string{}
	switch path {
	case humaPath:
		if len(call.Args) < 3 {
			break
		}
		method, id := "", ""
		var address ast.Expr
		switch fn.Name() {
		case "Register":
			fields := descriptorFields(call.Args[1])
			method = constantString(pkg.TypesInfo, fields["Method"])
			address = fields["Path"]
			id = constantString(pkg.TypesInfo, fields["OperationID"])
			if _, exists := fields["OperationID"]; exists && id == "" {
				return 0, r.fail(pkg, call, "HTTP operation ID must be a constant")
			}
		case "Get", "Put", "Post", "Patch", "Delete", "Head", "Options", "Trace", "Connect":
			method = strings.ToUpper(fn.Name())
			address = call.Args[1]
		default:
			return 0, r.fail(pkg, call, "unsupported Huma call during registration")
		}
		path, err := r.nativeAddress(pkg, address)
		if err != nil {
			return 0, err
		}
		if transport.ReservedPath(path) {
			return 0, r.fail(pkg, call, "business route uses a reserved management path")
		}
		identity, valid := resolvedRouteIdentity(path)
		if !slices.Contains([]string{"GET", "PUT", "POST", "PATCH", "DELETE", "HEAD", "OPTIONS", "TRACE", "CONNECT"}, method) || !valid {
			return 0, r.fail(pkg, call, "HTTP route method or resolved path is invalid")
		}
		rule = "HTTP route"
		values = append(values, method+" "+identity)
		if id != "" {
			if err := r.checkUnique(pkg, call, "HTTP operation ID", id); err != nil {
				return 0, err
			}
		}
	case mcpPath:
		if fn.Name() != "AddTool" || len(call.Args) < 2 {
			break
		}
		index := 1
		if fn.Signature().Recv() != nil {
			index = 0
		}
		name, err := r.nativeAddress(pkg, descriptorFields(call.Args[index])["Name"])
		if err != nil {
			return 0, err
		}
		if !toolNamePattern.MatchString(name) {
			return 0, r.fail(pkg, call, "resolved MCP tool name is invalid")
		}
		rule = "MCP tool name"
		values = append(values, name)
	}
	if len(values) == 0 {
		return 0, r.fail(pkg, call, "registration calls unapproved native code")
	}
	if r.accessOperations != nil {
		ids, diagnostic := gocheck.RegistrationAccess(r.root, pkg, call, r.accessRequirements[call])
		if diagnostic != nil {
			return 0, r.fail(pkg, call, diagnostic.Remediation)
		}
		if len(ids) == 0 {
			return 0, r.fail(pkg, call, "registration requires a canonical access operation identity")
		}
		for _, id := range ids {
			r.accessOperations[id] = true
		}
	}
	for _, value := range values {
		if err := r.checkUnique(pkg, call, rule, value); err != nil {
			return 0, err
		}
	}
	return 1, nil
}

func (r *analyzer) checkUnique(pkg *packages.Package, call *ast.CallExpr, kind, value string) error {
	id := kind + " " + value
	if first := r.seen[id]; first != "" {
		return r.fail(pkg, call, "duplicate "+kind+"; first registered at "+first)
	}
	position := pkg.Fset.PositionFor(call.Pos(), false)
	if local, err := filepath.Rel(r.root, position.Filename); err == nil && filepath.IsLocal(local) {
		position.Filename = filepath.ToSlash(local)
	}
	r.seen[id] = position.String()
	return nil
}
