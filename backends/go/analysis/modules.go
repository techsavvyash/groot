package check

import (
	"go/ast"
	"go/parser"
	"go/token"
	"slices"
	"strconv"

	"github.com/techsavvyash/groot/backends/go/declarations"
)

func permittedExports(modules map[string]declarations.Module, project string, from, to layer, pkg string) map[string]bool {
	owner := modules[project+"/"+from.feature]
	target := modules[project+"/"+to.feature]
	if !slices.Contains(owner.Imports, target.Name) {
		return nil
	}
	exports := make(map[string]bool)
	for _, port := range target.Exports {
		if port.Package == pkg {
			exports[port.Name] = true
		}
	}
	return exports
}

func checkExportReferences(filename, relative string, target pkg, exports map[string]bool) ([]Diagnostic, error) {
	fset := token.NewFileSet()
	file, err := parser.ParseFile(fset, filename, nil, 0)
	if err != nil {
		return nil, err
	}
	var diagnostics []Diagnostic
	report := func(position token.Pos, symbol string) {
		pos := fset.PositionFor(position, false)
		diagnostics = append(diagnostics, Diagnostic{
			Rule: "GRT102", File: relative, Line: pos.Line, Column: pos.Column,
			Chain:       []string{"app", target.ImportPath, symbol},
			Remediation: "Use an explicitly exported port from the imported module.",
		})
	}
	for _, spec := range file.Imports {
		path, err := strconv.Unquote(spec.Path.Value)
		if err != nil || path != target.ImportPath {
			continue
		}
		alias := target.Name
		if spec.Name != nil {
			alias = spec.Name.Name
		}
		if alias == "." || alias == "_" {
			report(spec.Pos(), alias)
			continue
		}
		ast.Inspect(file, func(node ast.Node) bool {
			selector, ok := node.(*ast.SelectorExpr)
			if !ok {
				return true
			}
			pkg, ok := selector.X.(*ast.Ident)
			if ok && pkg.Name == alias && pkg.Obj == nil && !exports[selector.Sel.Name] {
				report(selector.Sel.Pos(), selector.Sel.Name)
			}
			return true
		})
	}
	return diagnostics, nil
}
