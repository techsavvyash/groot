package check

import (
	"fmt"
	"go/ast"
	"go/constant"
	"go/token"
	"go/types"
	"maps"
	"path/filepath"
	"regexp"
	"slices"
	"strings"

	"github.com/techsavvyash/groot/backends/go/source"
	"golang.org/x/tools/go/packages"
	"golang.org/x/tools/go/types/typeutil"
)

const runtimeFault = "github.com/techsavvyash/groot/runtimes/go/fault"

var publicCode = regexp.MustCompile(`^[a-z][a-z0-9_-]*(\.[a-z][a-z0-9_-]*)+$`)

type faultEntry struct{ code, kind, file string }
type faultAnalyzer struct {
	root        string
	graph       map[string]pkg
	causes      map[types.Object]faultEntry
	codes       map[string]faultEntry
	diagnostics []Diagnostic
	functions   map[*types.Func]*ast.FuncDecl
}

func validateFaults(root string, graph map[string]pkg) ([]Diagnostic, error) {
	var paths []string
	required := false
	for _, path := range slices.Sorted(maps.Keys(graph)) {
		pkg := graph[path]
		if !pkg.local() || !strings.Contains(path, "/internal/") {
			continue
		}
		paths = append(paths, path)
		kind := pkg.layer().name
		for _, imp := range pkg.Imports {
			if imp == runtimeFault || strings.HasSuffix(imp, "/httpx") || strings.HasSuffix(imp, "/mcpx") ||
				(imp == "errors" || imp == "fmt") && (kind == "domain" || kind == "app" || kind == "ports/inbound") {
				required = true
			}
		}
	}
	if !required || len(paths) == 0 {
		return nil, nil
	}
	pkgs, err := source.Load(root, paths...)
	if err != nil {
		return nil, err
	}
	slices.SortFunc(pkgs, func(a, b *packages.Package) int { return strings.Compare(a.PkgPath, b.PkgPath) })
	r := faultAnalyzer{root: root, graph: graph, causes: make(map[types.Object]faultEntry), codes: make(map[string]faultEntry), functions: make(map[*types.Func]*ast.FuncDecl)}
	for _, pkg := range pkgs {
		if len(pkg.Errors) > 0 {
			return nil, fmt.Errorf("%s: Go error catalog package does not type-check", pkg.Errors[0].Pos)
		}
		if err := source.Ready(pkg); err != nil {
			return nil, err
		}
		for _, file := range pkg.Syntax {
			for _, declaration := range file.Decls {
				if fn, ok := declaration.(*ast.FuncDecl); ok && fn.Body != nil {
					if symbol, ok := pkg.TypesInfo.Defs[fn.Name].(*types.Func); ok {
						r.functions[symbol] = fn
					}
				}
			}
		}
		r.catalog(pkg)
	}
	for _, pkg := range pkgs {
		r.sentinels(pkg)
		r.handlers(pkg)
	}
	slices.SortStableFunc(r.diagnostics, func(a, b Diagnostic) int {
		if cmp := strings.Compare(a.File, b.File); cmp != 0 {
			return cmp
		}
		if a.Line != b.Line {
			return a.Line - b.Line
		}
		if a.Column != b.Column {
			return a.Column - b.Column
		}
		return strings.Compare(a.Rule, b.Rule)
	})
	return r.diagnostics, nil
}

func (r *faultAnalyzer) report(pkg *packages.Package, pos token.Pos, rule, fix string, chain ...string) {
	position := pkg.Fset.PositionFor(pos, false)
	file, err := filepath.Rel(r.root, position.Filename)
	if err != nil {
		file = position.Filename
	}
	r.diagnostics = append(r.diagnostics, Diagnostic{Rule: rule, File: filepath.ToSlash(file), Line: position.Line, Column: position.Column, Chain: chain, Remediation: fix})
}

func (r *faultAnalyzer) catalog(pkg *packages.Package) {
	symbol := pkg.Types.Scope().Lookup("Catalog")
	if symbol == nil {
		return
	}
	named, ok := types.Unalias(symbol.Type()).(*types.Named)
	if !ok || named.Obj().Pkg() == nil || named.Obj().Pkg().Path() != runtimeFault || named.Obj().Name() != "Catalog" {
		return
	}
	for _, initializer := range pkg.TypesInfo.InitOrder {
		if len(initializer.Lhs) != 1 || initializer.Lhs[0] != symbol {
			continue
		}
		literal, ok := ast.Unparen(initializer.Rhs).(*ast.CompositeLit)
		if !ok {
			r.report(pkg, symbol.Pos(), "GRT501", "Declare Catalog with a static fault.Catalog literal.")
			return
		}
		for _, item := range literal.Elts {
			r.catalogEntry(pkg, item)
		}
		return
	}
	r.report(pkg, symbol.Pos(), "GRT501", "Initialize Catalog with a static fault.Catalog literal.")
}

func (r *faultAnalyzer) catalogEntry(pkg *packages.Package, expr ast.Expr) {
	call, ok := ast.Unparen(expr).(*ast.CallExpr)
	if !ok || len(call.Args) != 4 || !callNamed(pkg, call, runtimeFault, "Define") {
		r.report(pkg, expr.Pos(), "GRT501", "Use fault.Define with a sentinel, literal code, kind and safe public message.")
		return
	}
	sentinel := faultReference(pkg, call.Args[0])
	code, kind, message := stringValue(pkg.TypesInfo, call.Args[1]), stringValue(pkg.TypesInfo, call.Args[2]), stringValue(pkg.TypesInfo, call.Args[3])
	if sentinel == nil || !publicCode.MatchString(code) || strings.HasPrefix(code, "groot.") || (kind != "invalid" && kind != "unavailable") || strings.TrimSpace(message) == "" {
		r.report(pkg, call.Pos(), "GRT501", "Use a named package sentinel, unique module code, valid fault kind and a public message.")
		return
	}
	if previous, exists := r.codes[code]; exists {
		r.report(pkg, call.Pos(), "GRT501", "Choose a unique public fault code.", code, previous.file)
		return
	}
	if previous, exists := r.causes[sentinel]; exists {
		r.report(pkg, call.Pos(), "GRT501", "Bind a sentinel once in its module's catalog.", sentinel.Name(), previous.file)
		return
	}
	entry := faultEntry{code: code, kind: kind, file: pkg.Fset.PositionFor(call.Pos(), false).String()}
	r.codes[code] = entry
	r.causes[sentinel] = entry
}

func faultReference(pkg *packages.Package, expr ast.Expr) types.Object {
	var object types.Object
	switch ref := ast.Unparen(expr).(type) {
	case *ast.Ident:
		object = pkg.TypesInfo.Uses[ref]
	case *ast.SelectorExpr:
		object = pkg.TypesInfo.Uses[ref.Sel]
	}
	if variable, ok := object.(*types.Var); ok && variable.Pkg() != nil && variable.Parent() == variable.Pkg().Scope() &&
		types.AssignableTo(variable.Type(), types.Universe.Lookup("error").Type()) {
		return variable
	}
	return nil
}

func callNamed(pkg *packages.Package, call *ast.CallExpr, path, name string) bool {
	if fn := typeutil.StaticCallee(pkg.TypesInfo, call); fn != nil && fn.Pkg() != nil {
		return fn.Pkg().Path() == path && fn.Name() == name
	}
	return false
}

func (r *faultAnalyzer) sentinels(pkg *packages.Package) {
	switch r.graph[pkg.PkgPath].layer().name {
	case "domain", "app", "ports/inbound":
	default:
		return
	}
	for _, name := range pkg.Types.Scope().Names() {
		if !strings.HasPrefix(name, "Err") {
			continue
		}
		sentinel, ok := pkg.Types.Scope().Lookup(name).(*types.Var)
		if !ok || !sentinel.Exported() || !types.AssignableTo(sentinel.Type(), types.Universe.Lookup("error").Type()) {
			continue
		}
		if _, exists := r.causes[sentinel]; !exists {
			r.report(pkg, sentinel.Pos(), "GRT502", "Bind this exported error sentinel in the module's fault catalog.", name)
		}
	}
}

func (r *faultAnalyzer) handlers(pkg *packages.Package) {
	if r.graph[pkg.PkgPath].layer().name != "adapters/inbound" {
		return
	}
	for _, file := range pkg.Syntax {
		ast.Inspect(file, func(node ast.Node) bool {
			call, ok := node.(*ast.CallExpr)
			if !ok {
				return true
			}
			switch {
			case callNamed(pkg, call, "github.com/techsavvyash/groot/runtimes/go/httpx", "Public"):
				r.allowed(pkg, call)
			case callNamed(pkg, call, "github.com/techsavvyash/groot/runtimes/go/mcpx", "Public"):
				r.allowed(pkg, call)
			case callNamed(pkg, call, humaPath, "Register") && len(call.Args) >= 3:
				r.httpFailures(pkg, call.Args[1], call.Args[2])
			}
			return true
		})
	}
}

func (r *faultAnalyzer) allowed(pkg *packages.Package, call *ast.CallExpr) {
	for _, arg := range call.Args[2:] {
		sentinel := faultReference(pkg, arg)
		if _, found := r.causes[sentinel]; !found {
			r.report(pkg, arg.Pos(), "GRT503", "Declare this operation failure using a sentinel from a module fault catalog.")
		}
	}
}

func (r *faultAnalyzer) httpFailures(pkg *packages.Package, operation, callback ast.Expr) {
	statuses := map[int64]bool{}
	if op, ok := ast.Unparen(operation).(*ast.CompositeLit); ok {
		for _, element := range op.Elts {
			field, ok := element.(*ast.KeyValueExpr)
			if !ok {
				continue
			}
			id, ok := field.Key.(*ast.Ident)
			if !ok || id.Name != "Errors" {
				continue
			}
			if values, ok := field.Value.(*ast.CompositeLit); ok {
				for _, value := range values.Elts {
					if number := pkg.TypesInfo.Types[value].Value; number != nil && number.Kind() == constant.Int {
						if status, ok := constant.Int64Val(number); ok {
							statuses[status] = true
						}
					}
				}
			}
		}
	}
	body := ast.Node(callback)
	var symbol *types.Func
	switch value := ast.Unparen(callback).(type) {
	case *ast.Ident:
		symbol, _ = pkg.TypesInfo.Uses[value].(*types.Func)
	case *ast.SelectorExpr:
		symbol, _ = pkg.TypesInfo.Uses[value.Sel].(*types.Func)
	case *ast.CallExpr:
		symbol = typeutil.StaticCallee(pkg.TypesInfo, value)
	}
	if fn := r.functions[symbol]; fn != nil && symbol.Pkg() == pkg.Types {
		body = fn.Body
	}
	ast.Inspect(body, func(node ast.Node) bool {
		call, ok := node.(*ast.CallExpr)
		if !ok || !callNamed(pkg, call, "github.com/techsavvyash/groot/runtimes/go/httpx", "Public") {
			return true
		}
		for _, argument := range call.Args[2:] {
			if failure, known := r.causes[faultReference(pkg, argument)]; known {
				status := int64(400)
				if failure.kind == "unavailable" {
					status = 503
				}
				if !statuses[status] {
					r.report(pkg, argument.Pos(), "GRT504", fmt.Sprintf("Include HTTP %d in huma.Operation.Errors for this declared public failure.", status), failure.code)
				}
			}
		}
		return true
	})
}
