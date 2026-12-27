package declarations

import (
	"errors"
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"go/types"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/techsavvyash/groot/backends/go/source"
	"github.com/techsavvyash/groot/internal/project"
	"golang.org/x/tools/go/types/typeutil"
)

// Application is the static application root. Legacy projects have no explicit root.
type Application struct {
	Explicit         bool
	ProtectedAccess  bool
	HeimdallAccess   bool
	Name             string
	ModulePaths      []string
	Hosts            []string
	customOperations []string
}

func ReadApplication(dir string) (Application, error) {
	return (SourceReader{new(source.Loader)}).ReadApplication(dir)
}

func (src SourceReader) ReadApplication(dir string) (Application, error) {
	return src.readApplication(dir, false)
}

// ReadAccessApplication also verifies the operations mounted by custom hosts.
func (src SourceReader) ReadAccessApplication(dir string) (Application, []string, error) {
	app, err := src.readApplication(dir, true)
	return app, app.customOperations, err
}

func (src SourceReader) readApplication(dir string, verifyCustom bool) (Application, error) {
	root, err := filepath.Abs(dir)
	if err != nil {
		return Application{}, err
	}
	base := filepath.Join(root, "internal", "bootstrap")
	appErr := exists(filepath.Join(base, "application.go"))
	hostErr := exists(filepath.Join(base, "transports.go"))
	if errors.Is(appErr, os.ErrNotExist) && errors.Is(hostErr, os.ErrNotExist) && !usesApplicationRoot(root) {
		return Application{}, nil
	}
	if appErr != nil || hostErr != nil {
		return Application{}, errors.New("explicit Go application requires internal/bootstrap/application.go and transports.go")
	}
	pkgs, err := src.Load(root, "./internal/bootstrap")
	if err != nil {
		return Application{}, err
	}
	pkg := pkgs[0]
	if len(pkg.Errors) > 0 {
		return Application{}, fmt.Errorf("%s: Go application declaration does not type-check", pkg.Errors[0].Pos)
	}
	if err := source.Ready(pkg); err != nil {
		return Application{}, err
	}
	baseReader := src.packageConfigReader(pkg, root)
	result, err := baseReader.applicationRoot(verifyCustom)
	if err != nil {
		return Application{}, err
	}
	manifest, err := project.Load(root)
	if err != nil {
		return Application{}, err
	}
	if manifest.Language != "go" || (!manifest.Legacy && manifest.Name != result.Name) {
		return Application{}, errors.New("native Go application name or language disagrees with groot.yaml")
	}
	if !manifest.Legacy {
		for _, host := range []struct {
			name    string
			enabled bool
		}{{"http", manifest.Transports.HTTP.Enabled}, {"mcp", manifest.Transports.MCP.Enabled}} {
			if host.enabled && !slices.Contains(result.Hosts, host.name) {
				return Application{}, fmt.Errorf("groot.yaml enables %s but the application does not declare that host", host.name)
			}
		}
	}
	return result, nil
}

func exists(path string) error {
	_, err := os.Lstat(path)
	return err
}

func usesApplicationRoot(root string) bool {
	file, err := parser.ParseFile(token.NewFileSet(), filepath.Join(root, "cmd", "service", "main.go"), nil, parser.SkipObjectResolution)
	if err != nil {
		return false
	}
	found := false
	ast.Inspect(file, func(node ast.Node) bool {
		if selected, ok := node.(*ast.SelectorExpr); ok && selected.Sel.Name == "RunApplication" {
			found = true
		}
		return !found
	})
	return found
}

func (r configReader) applicationRoot(verifyCustom bool) (Application, error) {
	result := Application{Explicit: true, ModulePaths: []string{}, Hosts: []string{}}
	obj := r.Types.Scope().Lookup("Application")
	if obj == nil || filepath.Base(r.Fset.PositionFor(obj.Pos(), false).Filename) != "application.go" {
		return result, errors.New("internal/bootstrap/application.go must declare var Application")
	}
	literal, ok := r.resolve(r.values[obj]).(*ast.CompositeLit)
	if !ok {
		return result, errors.New("internal/bootstrap/application.go must declare a static groot.Application literal")
	}
	named, ok := r.TypesInfo.TypeOf(literal).(*types.Named)
	if !ok || named.Obj().Pkg() == nil || named.Obj().Pkg().Path() != runtimePath || named.Obj().Name() != "Application" {
		return result, r.fail(literal, "expected a groot.Application declaration")
	}
	r.tracked[obj] = true
	var modules, transports ast.Expr
	for _, item := range literal.Elts {
		field, ok := item.(*ast.KeyValueExpr)
		if !ok {
			return result, r.fail(item, "use named application fields")
		}
		name := field.Key.(*ast.Ident).Name
		switch name {
		case "Name":
			value, err := r.string(field.Value)
			if err != nil {
				return result, err
			}
			result.Name = value
		case "Modules":
			modules = field.Value
		case "Transports":
			transports = field.Value
		case "Access":
			expression := r.resolve(field.Value)
			if id, ok := expression.(*ast.Ident); ok && r.TypesInfo.Uses[id] == types.Universe.Lookup("nil") {
				break
			}
			if address, ok := expression.(*ast.UnaryExpr); ok && address.Op == token.AND {
				result.ProtectedAccess = true
				break
			}
			if call, ok := expression.(*ast.CallExpr); ok && r.heimdallFunction(call.Fun) == "Must" {
				result.ProtectedAccess = true
				result.HeimdallAccess = r.heimdallPolicy(call)
				break
			}
			return result, r.fail(field.Value, "declare the access policy with an explicit addressable value or heimdallaccess.Must")
		}
	}
	if !familyName.MatchString(result.Name) || modules == nil || transports == nil {
		return result, r.fail(literal, "declare a project name, groot.Modules and Groot transports")
	}
	moduleCall, err := r.reader.call(modules, "Modules")
	if err != nil {
		return result, err
	}
	for _, expr := range moduleCall.Args {
		reference, ok := ast.Unparen(expr).(*ast.SelectorExpr)
		if !ok {
			return result, r.fail(expr, "reference a module's exported Module declaration")
		}
		obj, ok := r.TypesInfo.Uses[reference.Sel].(*types.Var)
		if !ok || obj.Pkg() == nil || obj.Name() != "Module" {
			return result, r.fail(expr, "reference a module's exported Module declaration")
		}
		prefix := strings.TrimSuffix(r.PkgPath, "/internal/bootstrap") + "/internal/"
		feature, local := strings.CutPrefix(obj.Pkg().Path(), prefix)
		if !local || !familyName.MatchString(feature) || slices.Contains(result.ModulePaths, obj.Pkg().Path()) {
			return result, r.fail(expr, "application modules must be unique declarations under internal/<feature>")
		}
		result.ModulePaths = append(result.ModulePaths, obj.Pkg().Path())
	}
	transportRef, ok := ast.Unparen(transports).(*ast.Ident)
	if !ok {
		return result, r.fail(transports, "reference Transports from internal/bootstrap/transports.go")
	}
	transportObj := r.TypesInfo.Uses[transportRef]
	if transportObj == nil || transportObj.Name() != "Transports" || filepath.Base(r.Fset.PositionFor(transportObj.Pos(), false).Filename) != "transports.go" {
		return result, r.fail(transports, "reference Transports from internal/bootstrap/transports.go")
	}
	r.tracked[transportObj] = true
	transportCall, err := r.reader.call(transports, "Transports")
	if err != nil {
		return result, err
	}
	var mounts []ast.Expr
	for _, expr := range transportCall.Args {
		call, ok := r.resolve(expr).(*ast.CallExpr)
		if !ok {
			return result, r.fail(expr, "expected a static native transport declaration")
		}
		fn := typeutil.StaticCallee(r.TypesInfo, call)
		if fn != nil && fn.Pkg() != nil && fn.Pkg().Path() == runtimePath+"/transport" && fn.Name() == "WithLifecycle" {
			method, ok := call.Fun.(*ast.SelectorExpr)
			if !ok {
				return result, r.fail(expr, "expected a static transport lifecycle declaration")
			}
			call, ok = r.resolve(method.X).(*ast.CallExpr)
			if !ok {
				return result, r.fail(expr, "expected a static custom transport declaration")
			}
			fn = typeutil.StaticCallee(r.TypesInfo, call)
		}
		if fn == nil || fn.Pkg() == nil {
			return result, r.fail(expr, "expected a static native transport declaration")
		}
		var host string
		switch fn.Pkg().Path() {
		case runtimePath + "/httpx":
			if fn.Name() != "Transport" {
				return result, r.fail(expr, "expected httpx.Transport()")
			}
			host = "http"
		case runtimePath + "/mcpx":
			if fn.Name() != "Transport" {
				return result, r.fail(expr, "expected mcpx.Transport()")
			}
			host = "mcp"
		case runtimePath + "/transport":
			if fn.Name() != "Custom" || len(call.Args) != 2 {
				return result, r.fail(expr, "expected transport.Custom with a static identifier and mount hook")
			}
			name, err := r.string(call.Args[0])
			if err != nil {
				return result, err
			}
			if name == "http" || name == "mcp" || !familyName.MatchString(name) {
				return result, r.fail(expr, "invalid custom transport identifier")
			}
			host = name
			if verifyCustom {
				mounts = append(mounts, call.Args[1])
			}
		default:
			return result, r.fail(expr, "unsupported native transport")
		}
		if slices.Contains(result.Hosts, host) {
			return result, r.fail(expr, "duplicate %s transport", host)
		}
		result.Hosts = append(result.Hosts, host)
	}
	if err := r.checkAssignments(); err != nil {
		return result, err
	}
	if len(mounts) != 0 {
		result.customOperations, err = r.customAccessOperations(mounts)
		if err != nil {
			return result, err
		}
	}
	return result, nil
}

// heimdallFunction recognizes package functions by their type-checker object.
// Resolving a package-local alias also tracks it for assignment checking.
func (r configReader) heimdallFunction(expression ast.Expr) string {
	var symbol types.Object
	switch value := r.resolve(expression).(type) {
	case *ast.Ident:
		symbol = r.TypesInfo.Uses[value]
	case *ast.SelectorExpr:
		symbol = r.TypesInfo.Uses[value.Sel]
	}
	fn, ok := symbol.(*types.Func)
	if !ok || fn.Pkg() == nil || fn.Pkg().Path() != runtimePath+"/access/heimdall" || fn != fn.Pkg().Scope().Lookup(fn.Name()) {
		return ""
	}
	return fn.Name()
}

func (r configReader) heimdallFactory(expression ast.Expr) bool {
	call, ok := r.resolve(expression).(*ast.CallExpr)
	if !ok {
		return false
	}
	name := r.heimdallFunction(call.Fun)
	return name == "New" || name == "NewWithBackend"
}

func (r configReader) heimdallPolicy(must *ast.CallExpr) bool {
	if len(must.Args) == 1 {
		return r.heimdallFactory(must.Args[0])
	}
	if len(must.Args) != 2 {
		return false
	}
	policy, policyOK := r.resolve(must.Args[0]).(*ast.Ident)
	failure, failureOK := r.resolve(must.Args[1]).(*ast.Ident)
	if !policyOK || !failureOK {
		return false
	}
	// A multi-result package variable initializer stays a single initializer
	// in the type checker. Both variables must come from the same call.
	for _, init := range r.TypesInfo.InitOrder {
		if len(init.Lhs) == 2 && init.Lhs[0] == r.TypesInfo.Uses[policy] &&
			init.Lhs[1] == r.TypesInfo.Uses[failure] && r.heimdallFactory(init.Rhs) {
			r.tracked[init.Lhs[0]] = true
			r.tracked[init.Lhs[1]] = true
			return true
		}
	}
	return false
}
