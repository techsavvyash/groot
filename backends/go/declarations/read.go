// Package declarations reads explicit Groot modules without running project code.
package declarations

import (
	"fmt"
	"go/ast"
	"go/constant"
	"go/parser"
	"go/token"
	"go/types"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"

	"github.com/techsavvyash/groot/backends/go/source"

	"golang.org/x/tools/go/packages"
	"golang.org/x/tools/go/types/typeutil"
)

const runtimePath = "github.com/techsavvyash/groot/runtimes/go"

type Module struct {
	Name, Path        string
	NamedFamilyLookup bool
	Providers         []Provider
	Families          []Family
	Registrations     []Registration
	Imports           []string
	ImportSources     map[string]token.Position
	Exports           []Port
	Source            token.Position
}

type Provider struct {
	Constructor, Package, Concrete, File string
	Line, Column                         int
	Cleanup, Fallible                    bool
	ParameterCount                       int
	Ports                                []Port
	Dependencies                         []NativeDependency
	OperationAliases                     map[string]string
}

type Port struct{ Name, Package string }

// NativeDependency identifies a named constructor input in Wire's type graph.
type NativeDependency struct {
	Name, Package string
	Pointer       bool
}

// SourceReader shares Go package evidence across declaration queries in a
// single read-only pass.
type SourceReader struct {
	*source.Loader
}

// Read checks explicit module.go entry points in feature order. Legacy features
// with only Wire declarations must remain usable during migration.
func Read(dir string) ([]Module, error) {
	return (SourceReader{new(source.Loader)}).Read(dir)
}

func (src SourceReader) Read(dir string) ([]Module, error) {
	root, err := filepath.Abs(dir)
	if err != nil {
		return nil, err
	}
	app, err := src.ReadApplication(root)
	if err != nil {
		return nil, err
	}
	features, err := os.ReadDir(filepath.Join(root, "internal"))
	if os.IsNotExist(err) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var patterns []string
	for _, f := range features {
		if !f.IsDir() {
			continue
		}
		name := "internal/" + f.Name() + "/module.go"
		file, err := parser.ParseFile(token.NewFileSet(), filepath.Join(root, name), nil, parser.SkipObjectResolution)
		if os.IsNotExist(err) {
			continue
		}
		if err != nil {
			return nil, err
		}
		for _, decl := range file.Decls {
			if gen, ok := decl.(*ast.GenDecl); ok && gen.Tok == token.VAR {
				for _, spec := range gen.Specs {
					for _, id := range spec.(*ast.ValueSpec).Names {
						if id.Name == "Module" {
							patterns = append(patterns, "./internal/"+f.Name())
						}
					}
				}
			}
		}
	}
	if len(patterns) == 0 {
		if app.Explicit && len(app.ModulePaths) > 0 {
			return nil, fmt.Errorf("application declares modules without module.go entry points")
		}
		return nil, nil
	}
	pkgs, err := src.Load(root, patterns...)
	if err != nil {
		return nil, err
	}
	slices.SortFunc(pkgs, func(a, b *packages.Package) int { return strings.Compare(a.PkgPath, b.PkgPath) })
	var modules []Module
	seen := map[string]string{}
	for _, p := range pkgs {
		if len(p.Errors) > 0 {
			return nil, fmt.Errorf("%s; check go.mod and run go mod tidy", p.Errors[0])
		}
		if err := source.Ready(p); err != nil {
			return nil, err
		}
		obj := p.Types.Scope().Lookup("Module")
		if obj == nil || filepath.Base(p.Fset.PositionFor(obj.Pos(), false).Filename) != "module.go" {
			continue
		}
		typ, ok := obj.Type().(*types.Named)
		if !ok || typ.Obj().Pkg() == nil || typ.Obj().Pkg().Path() != runtimePath || typ.Obj().Name() != "Module" {
			continue
		}
		r := reader{Package: p, source: src, root: root, seen: seen, values: map[types.Object]ast.Expr{}}
		for _, init := range p.TypesInfo.InitOrder {
			if len(init.Lhs) == 1 {
				r.values[init.Lhs[0]] = init.Rhs
			}
		}
		m, err := r.module(obj)
		if err != nil {
			return nil, err
		}
		// A service may still pin a runtime from before Module.Family.
		lookup, _, _ := types.LookupFieldOrMethod(typ, false, nil, "Family")
		_, m.NamedFamilyLookup = lookup.(*types.Func)
		if app.Explicit {
			if !slices.Contains(app.ModulePaths, m.Path) {
				return nil, fmt.Errorf("%s: module %s is missing from bootstrap.Application.Modules", m.Source, m.Name)
			}
			for _, registration := range m.Registrations {
				if !slices.Contains(app.Hosts, registration.Host) {
					return nil, fmt.Errorf("%s: %s registration requires a declared application transport", m.Source, registration.Host)
				}
			}
		}
		modules = append(modules, m)
	}
	if app.Explicit && len(modules) != len(app.ModulePaths) {
		return nil, fmt.Errorf("application references a module without a static module.go entry point")
	}
	if _, err := Graph(modules); err != nil {
		return nil, err
	}
	if err := validateImports(modules); err != nil {
		return nil, err
	}
	return modules, nil
}

type reader struct {
	*packages.Package
	source      SourceReader
	root        string
	seen        map[string]string
	values      map[types.Object]ast.Expr
	familySites map[string]familySite
}

func (r reader) pos(n ast.Node) token.Position {
	p := r.Fset.PositionFor(n.Pos(), false)
	if rel, err := filepath.Rel(r.root, p.Filename); err == nil {
		p.Filename = filepath.ToSlash(rel)
	}
	return p
}

func (r reader) fail(n ast.Node, msg string, args ...any) error {
	return fmt.Errorf("%s: %s", r.pos(n), fmt.Sprintf(msg, args...))
}

func (r reader) resolve(expr ast.Expr) ast.Expr {
	for expr != nil {
		expr = ast.Unparen(expr)
		id, ok := expr.(*ast.Ident)
		if !ok {
			return expr
		}
		init := r.values[r.TypesInfo.Uses[id]]
		if init == nil {
			return expr
		}
		expr = init
	}
	return nil
}

func (r reader) call(expr ast.Expr, name string) (*ast.CallExpr, error) {
	c, ok := r.resolve(expr).(*ast.CallExpr)
	if ok && !c.Ellipsis.IsValid() {
		f := typeutil.StaticCallee(r.TypesInfo, c)
		if f != nil && f.Pkg() != nil && f.Pkg().Path() == runtimePath && f.Name() == name {
			return c, nil
		}
	}
	return nil, r.fail(expr, "expected a static Groot %s declaration", name)
}

func (r reader) module(obj types.Object) (Module, error) {
	m := Module{Path: r.PkgPath}
	lit, ok := r.resolve(r.values[obj]).(*ast.CompositeLit)
	if !ok {
		return m, fmt.Errorf("internal/%s/module.go: expected a static groot.Module literal", path.Base(m.Path))
	}
	m.Source = r.pos(lit)
	var services, families, imports, exports, httpRegistrations, mcpRegistrations ast.Expr
	for _, elem := range lit.Elts {
		kv, ok := elem.(*ast.KeyValueExpr)
		if !ok {
			return m, r.fail(elem, "use named fields in groot.Module")
		}
		switch kv.Key.(*ast.Ident).Name {
		case "Name":
			v := r.TypesInfo.Types[kv.Value].Value
			if v != nil && v.Kind() == constant.String {
				m.Name = constant.StringVal(v)
			}
		case "Services":
			services = kv.Value
		case "Families":
			families = kv.Value
		case "Imports":
			imports = kv.Value
		case "Exports":
			exports = kv.Value
		case "HTTP":
			httpRegistrations = kv.Value
		case "MCP":
			mcpRegistrations = kv.Value
		}
	}
	if m.Name != path.Base(m.Path) {
		return m, r.fail(lit, "Module.Name must be the feature name %q", path.Base(m.Path))
	}
	if services != nil {
		group, err := r.call(services, "Services")
		if err != nil {
			return m, err
		}
		for _, expr := range group.Args {
			p, err := r.provider(expr)
			if err != nil {
				return m, err
			}
			m.Providers = append(m.Providers, p)
		}
	}
	if families != nil {
		var err error
		m.Families, err = r.families(families)
		if err != nil {
			return m, err
		}
	}
	for _, host := range []struct {
		name string
		expr ast.Expr
	}{{"http", httpRegistrations}, {"mcp", mcpRegistrations}} {
		if host.expr == nil {
			continue
		}
		registrations, err := r.transportRegistrations(m, host.name, host.expr)
		if err != nil {
			return m, err
		}
		m.Registrations = append(m.Registrations, registrations...)
	}
	if err := r.boundaries(&m, imports, exports); err != nil {
		return m, err
	}
	if err := validatePortOwner(m, m.Providers); err != nil {
		return m, err
	}
	for _, family := range m.Families {
		for _, candidate := range family.Candidates {
			if err := validatePortOwner(m, []Provider{candidate.Provider}); err != nil {
				return m, err
			}
		}
	}
	return m, nil
}

func (r reader) unique(n ast.Node, kind, name string) error {
	key := kind + " " + name
	if first, ok := r.seen[key]; ok {
		if kind == "provider" {
			return &GraphError{Rule: "GRT203", Position: r.pos(n), Chain: []string{name}, Remediation: "Remove the duplicate provider declaration or give each candidate a distinct constructor and concrete type."}
		}
		return r.fail(n, "duplicate %s (first declared at %s)", key, first)
	}
	r.seen[key] = r.pos(n).String()
	return nil
}

func (r reader) provider(expr ast.Expr) (Provider, error) {
	var p Provider
	as, err := r.call(expr, "As")
	if err != nil {
		return p, err
	}
	sel, ok := as.Fun.(*ast.SelectorExpr)
	if !ok || len(as.Args) == 0 {
		return p, r.fail(as, "provide at least one port with .As(groot.Port[T]())")
	}
	provide, err := r.call(sel.X, "Provide")
	if err != nil {
		return p, err
	}
	p, ptr, err := r.constructor(provide)
	if err != nil {
		return p, err
	}
	if err := r.unique(provide, "provider", p.Package+"."+p.Concrete); err != nil {
		return p, err
	}
	ports, types, err := r.ports(as.Args)
	if err != nil {
		return p, err
	}
	for i, t := range types {
		if !implements(ptr, t) {
			return p, r.fail(as.Args[i], "%s does not implement %s", ptr, t)
		}
	}
	p.Ports = ports
	p.OperationAliases = inboundAliases(p, types)
	return p, nil
}

func (r reader) constructor(provide *ast.CallExpr) (Provider, *types.Pointer, error) {
	var p Provider
	arg := r.resolve(provide.Args[0])
	var obj types.Object
	switch ref := arg.(type) {
	case *ast.SelectorExpr:
		obj = r.TypesInfo.Uses[ref.Sel]
	case *ast.Ident:
		obj = r.TypesInfo.Uses[ref]
	}
	ctor, ok := obj.(*types.Func)
	if !ok || ctor.Pkg() == nil || !ctor.Exported() || ctor.Signature().Recv() != nil || ctor.Signature().TypeParams().Len() != 0 {
		return p, nil, r.fail(arg, "expected an exported constructor function")
	}
	res := ctor.Signature().Results()
	if !validResults(res) {
		return p, nil, r.fail(arg, "%s must return *T optionally followed by func() and error", ctor.Name())
	}
	ptr, ok := res.At(0).Type().(*types.Pointer)
	if !ok {
		return p, nil, r.fail(arg, "%s must return a pointer to a named concrete type", ctor.Name())
	}
	base, ok := ptr.Elem().(*types.Named)
	if !ok || base.Obj().Pkg() != ctor.Pkg() || !base.Obj().Exported() || base.TypeArgs().Len() != 0 || types.IsInterface(base) {
		return p, nil, r.fail(arg, "expected pointer to exported concrete type in constructor package")
	}
	pos := r.pos(provide)
	p = Provider{Constructor: ctor.Name(), Package: ctor.Pkg().Path(), Concrete: base.Obj().Name(), File: pos.Filename, Line: pos.Line, Column: pos.Column}
	p.ParameterCount = ctor.Signature().Params().Len()
	p.Fallible = types.Identical(res.At(res.Len()-1).Type(), types.Universe.Lookup("error").Type())
	p.Cleanup = res.Len() == 3 || res.Len() == 2 && !p.Fallible
	for param := range ctor.Signature().Params().Variables() {
		input := types.Unalias(param.Type())
		pointer, isPointer := input.(*types.Pointer)
		if isPointer {
			input = types.Unalias(pointer.Elem())
		}
		if named, ok := input.(*types.Named); ok && named.Obj().Pkg() != nil {
			p.Dependencies = append(p.Dependencies, NativeDependency{Name: named.Obj().Name(), Package: named.Obj().Pkg().Path(), Pointer: isPointer})
		}
	}
	return p, ptr, nil
}

func implements(ptr *types.Pointer, port *types.Named) bool {
	return types.Implements(ptr, port.Underlying().(*types.Interface))
}

func (r reader) ports(expressions []ast.Expr) ([]Port, []*types.Named, error) {
	var ports []Port
	var contracts []*types.Named
	for _, port := range expressions {
		t, err := r.portType(port)
		if err != nil {
			return nil, nil, err
		}
		if err := r.unique(port, "port", t.String()); err != nil {
			return nil, nil, err
		}
		ports = append(ports, Port{t.Obj().Name(), t.Obj().Pkg().Path()})
		contracts = append(contracts, t)
	}
	return ports, contracts, nil
}

func (r reader) portType(expr ast.Expr) (*types.Named, error) {
	call, err := r.call(expr, "Port")
	if err != nil {
		return nil, err
	}
	index, ok := call.Fun.(*ast.IndexExpr)
	if !ok {
		return nil, r.fail(call, "expected groot.Port[T]()")
	}
	t, ok := types.Unalias(r.TypesInfo.TypeOf(index.Index)).(*types.Named)
	if !ok || !types.IsInterface(t) || t.Obj().Pkg() == nil || !t.Obj().Exported() || t.TypeArgs().Len() != 0 {
		return nil, r.fail(call, "expected an exported named interface port")
	}
	return t, nil
}

func validResults(res *types.Tuple) bool {
	n := res.Len()
	if n > 1 && types.Identical(res.At(n-1).Type(), types.Universe.Lookup("error").Type()) {
		n--
	}
	return n == 1 || n == 2 && types.Identical(res.At(1).Type(), types.NewSignatureType(nil, nil, nil, nil, nil, false))
}
