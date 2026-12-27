package contracts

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
	"sync"

	gocheck "github.com/techsavvyash/groot/backends/go/analysis"
	"github.com/techsavvyash/groot/backends/go/declarations"
	gosource "github.com/techsavvyash/groot/backends/go/source"
	"github.com/techsavvyash/groot/internal/project"
	"github.com/techsavvyash/groot/runtimes/go/config"
	"golang.org/x/tools/go/packages"
	"golang.org/x/tools/go/types/typeutil"
)

const (
	humaPath    = "github.com/danielgtaylor/huma/v2"
	mcpPath     = "github.com/modelcontextprotocol/go-sdk/mcp"
	runtimePath = "github.com/techsavvyash/groot/runtimes/go"
)

type entry struct {
	pkg, name, receiver string
	args                []string
}
type registrationPlan struct {
	entries          []entry
	sources          map[string][]byte
	accessOperations []string
}

type function struct {
	pkg         *packages.Package
	declaration *ast.FuncDecl
	object      *types.Func
}

type configurationBindings struct {
	definitions []config.Definition
	bindings    map[declarations.ConfigBinding]string
}

type analyzer struct {
	root               string
	packages           map[string]*packages.Package
	functions          map[*types.Func]function
	seen               map[string]string
	patches            map[ast.Node]sourcePatch
	snapshots          map[*types.Var]bool
	bindings           func() (configurationBindings, error)
	settingsDirectory  string
	environment        string
	effective          map[string]string
	accessOperations   map[string]bool
	accessRequirements map[*ast.CallExpr][]string
}

func inspect(root string, manifest project.Manifest, environment string, src declarations.SourceReader, collectAccess bool) (*registrationPlan, error) {
	profile := manifest.Transports
	var app declarations.Application
	var customOperations []string
	var err error
	if collectAccess {
		app, customOperations, err = src.ReadAccessApplication(root)
	} else {
		app, err = src.ReadApplication(root)
	}
	if err != nil {
		return nil, err
	}
	if collectAccess && !app.Explicit {
		return nil, fmt.Errorf("access operations require an explicit native Go application declaration")
	}
	selected := map[string]bool{}
	var modules []declarations.Module
	if app.Explicit {
		modules, err = src.Read(root)
		if err != nil {
			return nil, err
		}
		for _, module := range modules {
			for _, reg := range module.Registrations {
				selected[reg.Package+"."+reg.Function] = true
			}
		}
	}
	pkgs, captured, err := gosource.LoadCaptured(root, "./...")
	if err != nil {
		return nil, err
	}
	slices.SortFunc(pkgs, func(a, b *packages.Package) int { return strings.Compare(a.PkgPath, b.PkgPath) })
	r := analyzer{
		root: root, packages: make(map[string]*packages.Package), functions: make(map[*types.Func]function),
		seen: make(map[string]string), patches: make(map[ast.Node]sourcePatch), snapshots: make(map[*types.Var]bool),
		bindings: sync.OnceValues(func() (configurationBindings, error) {
			definitions, bindings, err := src.ReadConfigBindings(root)
			return configurationBindings{definitions, bindings}, err
		}),
		settingsDirectory: filepath.Join(root, manifest.Config.Directory), environment: environment, effective: make(map[string]string),
	}
	if collectAccess {
		r.accessOperations = map[string]bool{}
		for _, operation := range customOperations {
			r.accessOperations[operation] = true
		}
		r.accessRequirements = gocheck.AccessRequirements(pkgs, modules)
	}
	var candidates []function
	for _, pkg := range pkgs {
		if len(pkg.Errors) != 0 {
			return nil, fmt.Errorf("%s: Go source must type-check before contract export", pkg.Errors[0].Pos)
		}
		if err := gosource.Ready(pkg); err != nil {
			return nil, err
		}
		r.packages[pkg.PkgPath] = pkg
		for _, file := range pkg.Syntax {
			for _, decl := range file.Decls {
				native, ok := decl.(*ast.FuncDecl)
				if !ok || native.Body == nil {
					continue
				}
				object, ok := pkg.TypesInfo.Defs[native.Name].(*types.Func)
				if !ok {
					continue
				}
				fn := function{pkg: pkg, declaration: native, object: object}
				r.functions[object] = fn
				for parameter := range object.Signature().Params().Variables() {
					if isConfigSnapshot(parameter.Type()) {
						r.snapshots[parameter] = true
					}
				}
				registered := selected[pkg.PkgPath+"."+object.Name()] && object.Signature().Recv() == nil
				legacy := !app.Explicit && object.Exported() && strings.Contains(pkg.PkgPath, "/adapters/inbound") && strings.HasPrefix(object.Name(), "Register")
				if registered || legacy {
					candidates = append(candidates, fn)
				}
			}
		}
	}
	entries := make(map[*types.Func]entry)
	for _, fn := range candidates {
		entry, ok, err := r.entry(fn, profile)
		if err != nil {
			return nil, err
		}
		if ok {
			entries[fn.object] = entry
		}
	}
	if collectAccess && len(entries) != len(selected) {
		return nil, fmt.Errorf("could not resolve every declared native registration")
	}
	nested := make(map[*types.Func]bool)
	for _, fn := range candidates {
		if _, ok := entries[fn.object]; !ok {
			continue
		}
		ast.Inspect(fn.declaration.Body, func(node ast.Node) bool {
			if _, ok := node.(*ast.FuncLit); ok {
				return false
			}
			if call, ok := node.(*ast.CallExpr); ok {
				callee := typeutil.StaticCallee(fn.pkg.TypesInfo, call)
				if _, inside := entries[callee]; inside && callee != fn.object {
					nested[callee] = true
				}
			}
			return true
		})
	}
	var result []entry
	checked := make(map[string]bool)
	for _, fn := range candidates {
		entry, ok := entries[fn.object]
		if !ok || (!app.Explicit && nested[fn.object]) {
			continue
		}
		if err := r.safePackage(fn.pkg, checked); err != nil {
			return nil, err
		}
		count, err := r.safeFunction(fn, map[*types.Func]bool{})
		if err != nil {
			return nil, err
		}
		if count == 0 {
			return nil, r.fail(fn.pkg, fn.declaration, "registration has no static native routes or tools")
		}
		result = append(result, entry)
	}
	if len(entries) > 0 && len(result) == 0 {
		return nil, fmt.Errorf("native registrations form a call cycle")
	}
	sources := make(map[string][]byte)
	for _, name := range slices.Sorted(maps.Keys(checked)) {
		pkg := r.packages[name]
		for _, file := range pkg.Syntax {
			filename := pkg.Fset.PositionFor(file.Pos(), false).Filename
			if data, ok := captured[filename]; ok {
				sources[filename] = data
			}
		}
	}
	if err := applyAddressPatches(sources, r.patches); err != nil {
		return nil, err
	}
	return &registrationPlan{entries: result, sources: sources, accessOperations: slices.Sorted(maps.Keys(r.accessOperations))}, nil
}

func (r *analyzer) entry(fn function, profile project.Transports) (entry, bool, error) {
	result := entry{pkg: fn.pkg.PkgPath, name: fn.object.Name()}
	sig := fn.object.Signature()
	hasHost, enabled := false, false
	for parameter := range sig.Params().Variables() {
		host := hostType(parameter.Type())
		if host != "" {
			hasHost = true
			enabled = enabled || (host == "http" && profile.HTTP.Enabled) || (host == "mcp" && profile.MCP.Enabled)
		}
		result.args = append(result.args, host)
	}
	if !hasHost || !enabled {
		return entry{}, false, nil
	}
	for index, kind := range result.args {
		if kind != "" {
			continue
		}
		param := sig.Params().At(index)
		if isConfigSnapshot(param.Type()) {
			result.args[index] = "settings"
			continue
		}
		if !types.IsInterface(param.Type()) {
			return entry{}, false, r.fail(fn.pkg, fn.declaration, "exported registrations can only receive native hosts, configuration snapshots and inert interface dependencies")
		}
	}
	if receiver := sig.Recv(); receiver != nil {
		t := receiver.Type()
		if pointer, ok := t.(*types.Pointer); ok {
			t = pointer.Elem()
		}
		named, ok := t.(*types.Named)
		if !ok || !named.Obj().Exported() || named.TypeArgs().Len() != 0 {
			return entry{}, false, r.fail(fn.pkg, fn.declaration, "registration receiver requires an exported native controller type")
		}
		result.receiver = named.Obj().Name()
	}
	if sig.Results().Len() != 0 || sig.Variadic() || sig.TypeParams().Len() != 0 {
		return entry{}, false, r.fail(fn.pkg, fn.declaration, "registration must return no results and have fixed native arguments")
	}
	return result, true, nil
}

func isConfigSnapshot(t types.Type) bool {
	named, ok := types.Unalias(t).(*types.Named)
	return ok && named.Obj().Pkg() != nil && named.Obj().Pkg().Path() == runtimePath+"/config" && named.Obj().Name() == "Snapshot"
}

func hostType(t types.Type) string {
	if pointer, ok := types.Unalias(t).(*types.Pointer); ok {
		if named, ok := types.Unalias(pointer.Elem()).(*types.Named); ok && named.Obj().Pkg() != nil && named.Obj().Pkg().Path() == mcpPath && named.Obj().Name() == "Server" {
			return "mcp"
		}
	}
	if named, ok := types.Unalias(t).(*types.Named); ok && named.Obj().Pkg() != nil && named.Obj().Pkg().Path() == humaPath && named.Obj().Name() == "API" {
		return "http"
	}
	return ""
}

func (r *analyzer) fail(pkg *packages.Package, node ast.Node, message string) error {
	position := pkg.Fset.PositionFor(node.Pos(), false)
	if relative, err := filepath.Rel(r.root, position.Filename); err == nil && filepath.IsLocal(relative) {
		position.Filename = filepath.ToSlash(relative)
	}
	return fmt.Errorf("%s: %s", position, message)
}

func constantString(info *types.Info, expr ast.Expr) string {
	if value := info.Types[expr].Value; value != nil && value.Kind() == constant.String {
		return constant.StringVal(value)
	}
	return ""
}

func descriptorFields(expr ast.Expr) map[string]ast.Expr {
	expr = ast.Unparen(expr)
	if address, ok := expr.(*ast.UnaryExpr); ok && address.Op == token.AND {
		expr = ast.Unparen(address.X)
	}
	literal, ok := expr.(*ast.CompositeLit)
	if !ok {
		return nil
	}
	fields := make(map[string]ast.Expr)
	for _, element := range literal.Elts {
		if field, ok := element.(*ast.KeyValueExpr); ok {
			if name, ok := field.Key.(*ast.Ident); ok {
				fields[name.Name] = field.Value
			}
		}
	}
	return fields
}
