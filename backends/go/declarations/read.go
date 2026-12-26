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

	"golang.org/x/tools/go/packages"
	"golang.org/x/tools/go/types/typeutil"
)

const runtimePath = "github.com/techsavvyash/groot/runtimes/go"

type Module struct {
	Name, Path string
	Providers  []Provider
}

type Provider struct {
	Constructor, Package, Concrete, File string
	Line                                 int
	Ports                                []Port
}

type Port struct{ Name, Package string }

// Read checks explicit module.go entry points in feature order. Legacy features
// with only Wire declarations must remain usable during migration.
func Read(dir string) ([]Module, error) {
	root, err := filepath.Abs(dir)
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
		return nil, nil
	}
	pkgs, err := packages.Load(&packages.Config{Dir: root, Mode: packages.LoadSyntax}, patterns...)
	if err != nil {
		return nil, err
	}
	slices.SortFunc(pkgs, func(a, b *packages.Package) int { return strings.Compare(a.PkgPath, b.PkgPath) })
	var modules []Module
	seen := map[string]string{}
	for _, p := range pkgs {
		if len(p.Errors) > 0 {
			return nil, fmt.Errorf("%s", p.Errors[0])
		}
		obj := p.Types.Scope().Lookup("Module")
		if obj == nil || filepath.Base(p.Fset.PositionFor(obj.Pos(), false).Filename) != "module.go" {
			continue
		}
		typ, ok := obj.Type().(*types.Named)
		if !ok || typ.Obj().Pkg() == nil || typ.Obj().Pkg().Path() != runtimePath || typ.Obj().Name() != "Module" {
			continue
		}
		r := reader{Package: p, root: root, seen: seen, values: map[types.Object]ast.Expr{}}
		for _, init := range p.TypesInfo.InitOrder {
			if len(init.Lhs) == 1 {
				r.values[init.Lhs[0]] = init.Rhs
			}
		}
		m, err := r.module(obj)
		if err != nil {
			return nil, err
		}
		modules = append(modules, m)
	}
	if _, err := Graph(modules); err != nil {
		return nil, err
	}
	return modules, nil
}

type reader struct {
	*packages.Package
	root   string
	seen   map[string]string
	values map[types.Object]ast.Expr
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
	var services ast.Expr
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
		}
	}
	if m.Name != path.Base(m.Path) {
		return m, r.fail(lit, "Module.Name must be the feature name %q", path.Base(m.Path))
	}
	if services == nil {
		return m, nil
	}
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
	return m, nil
}

func (r reader) unique(n ast.Node, kind, name string) error {
	key := kind + " " + name
	if first, ok := r.seen[key]; ok {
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
		return p, r.fail(arg, "expected an exported constructor function")
	}
	res := ctor.Signature().Results()
	if !validResults(res) {
		return p, r.fail(arg, "%s must return *T optionally followed by func() and error", ctor.Name())
	}
	ptr, ok := res.At(0).Type().(*types.Pointer)
	if !ok {
		return p, r.fail(arg, "%s must return a pointer to a named concrete type", ctor.Name())
	}
	base, ok := ptr.Elem().(*types.Named)
	if !ok || base.Obj().Pkg() != ctor.Pkg() || !base.Obj().Exported() || base.TypeArgs().Len() != 0 || types.IsInterface(base) {
		return p, r.fail(arg, "expected pointer to exported concrete type in constructor package")
	}
	pos := r.pos(provide)
	p = Provider{Constructor: ctor.Name(), Package: ctor.Pkg().Path(), Concrete: base.Obj().Name(), File: pos.Filename, Line: pos.Line}
	if err := r.unique(provide, "provider", p.Package+"."+p.Concrete); err != nil {
		return p, err
	}
	for _, port := range as.Args {
		c, err := r.call(port, "Port")
		if err != nil {
			return p, err
		}
		index, ok := c.Fun.(*ast.IndexExpr)
		if !ok {
			return p, r.fail(c, "expected groot.Port[T]()")
		}
		t, ok := r.TypesInfo.TypeOf(index.Index).(*types.Named)
		if !ok || !types.IsInterface(t) || t.Obj().Pkg() == nil || !t.Obj().Exported() || t.TypeArgs().Len() != 0 {
			return p, r.fail(c, "expected an exported named interface port")
		}
		if !types.Implements(ptr, t.Underlying().(*types.Interface)) {
			return p, r.fail(c, "%s does not implement %s", ptr, t)
		}
		if err := r.unique(c, "port", t.String()); err != nil {
			return p, err
		}
		p.Ports = append(p.Ports, Port{t.Obj().Name(), t.Obj().Pkg().Path()})
	}
	return p, nil
}

func validResults(res *types.Tuple) bool {
	n := res.Len()
	if n > 1 && types.Identical(res.At(n-1).Type(), types.Universe.Lookup("error").Type()) {
		n--
	}
	return n == 1 || n == 2 && types.Identical(res.At(1).Type(), types.NewSignatureType(nil, nil, nil, nil, nil, false))
}
