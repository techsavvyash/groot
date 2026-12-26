package declarations

import (
	"go/ast"
	"go/types"

	"golang.org/x/tools/go/packages"
	"golang.org/x/tools/go/types/typeutil"
)

// ReachableCalls returns source calls executed by explicit native registrations.
// A registered operation's callback is not executed while mounting its route.
func ReachableCalls(pkgs []*packages.Package, modules []Module) map[*ast.CallExpr]bool {
	type function struct {
		pkg  *packages.Package
		body *ast.BlockStmt
	}
	functions := make(map[*types.Func]function)
	byPath := make(map[string]*packages.Package)
	for _, pkg := range pkgs {
		byPath[pkg.PkgPath] = pkg
		for _, file := range pkg.Syntax {
			for _, decl := range file.Decls {
				if fn, ok := decl.(*ast.FuncDecl); ok && fn.Body != nil {
					if symbol, ok := pkg.TypesInfo.Defs[fn.Name].(*types.Func); ok {
						functions[symbol.Origin()] = function{pkg, fn.Body}
					}
				}
			}
		}
	}
	reachable := make(map[*ast.CallExpr]bool)
	visited := make(map[*types.Func]bool)
	var visit func(*types.Func)
	visit = func(symbol *types.Func) {
		symbol = symbol.Origin()
		if visited[symbol] {
			return
		}
		visited[symbol] = true
		fn, ok := functions[symbol]
		if !ok {
			return
		}
		ast.Inspect(fn.body, func(node ast.Node) bool {
			switch node := node.(type) {
			case *ast.FuncLit:
				return false
			case *ast.CallExpr:
				reachable[node] = true
				if callee := typeutil.StaticCallee(fn.pkg.TypesInfo, node); callee != nil {
					visit(callee)
				}
			}
			return true
		})
	}
	for _, module := range modules {
		for _, registration := range module.Registrations {
			pkg := byPath[registration.Package]
			if pkg == nil || pkg.Types == nil {
				continue
			}
			if symbol, ok := pkg.Types.Scope().Lookup(registration.Function).(*types.Func); ok {
				visit(symbol)
			}
		}
	}
	return reachable
}
