package check

import (
	"go/ast"
	"go/types"
	"path/filepath"
	"slices"
	"strings"

	"github.com/techsavvyash/groot/backends/go/source"
)

func domainPurity(root string, graph map[string]pkg, loader *source.Loader) ([]Diagnostic, error) {
	var patterns []string
	for _, pkg := range graph {
		if pkg.layer().name == "domain" {
			patterns = append(patterns, pkg.ImportPath)
		}
	}
	if len(patterns) == 0 {
		return nil, nil
	}
	slices.Sort(patterns)
	packages, err := loader.Load(root, patterns...)
	if err != nil {
		return nil, err
	}
	var diagnostics []Diagnostic
	for _, pkg := range packages {
		if err := source.Ready(pkg); err != nil {
			return nil, err
		}
		for _, file := range pkg.Syntax {
			ast.Inspect(file, func(node ast.Node) bool {
				identifier, ok := node.(*ast.Ident)
				if !ok {
					return true
				}
				capability := domainCapability(pkg.TypesInfo.Uses[identifier])
				if capability == "" {
					return true
				}
				position := pkg.Fset.Position(identifier.Pos())
				relative, err := filepath.Rel(root, position.Filename)
				if err == nil {
					diagnostics = append(diagnostics, Diagnostic{"GRT101", filepath.ToSlash(relative), position.Line, position.Column, []string{pkg.PkgPath, capability}, fixes["domain"]})
				}
				return true
			})
		}
	}
	slices.SortFunc(diagnostics, func(a, b Diagnostic) int {
		if a.File != b.File {
			return strings.Compare(a.File, b.File)
		}
		if a.Line != b.Line {
			return a.Line - b.Line
		}
		return a.Column - b.Column
	})
	return diagnostics, nil
}

func domainCapability(object types.Object) string {
	switch function := object.(type) {
	case *types.Builtin:
		if function.Name() == "print" || function.Name() == "println" {
			return function.Name()
		}
	case *types.Func:
		if pkg := function.Pkg(); pkg != nil && function.Parent() == pkg.Scope() && impureFunction(pkg.Path(), function.Name()) {
			return pkg.Path() + "." + function.Name()
		}
	}
	return ""
}

func impureFunction(path, name string) bool {
	switch path {
	case "fmt":
		switch name {
		case "Print", "Printf", "Println", "Fprint", "Fprintf", "Fprintln", "Scan", "Scanf", "Scanln", "Fscan", "Fscanf", "Fscanln":
			return true
		}
	case "time":
		switch name {
		case "Now", "Since", "Until", "Sleep", "After", "AfterFunc", "Tick", "NewTicker", "NewTimer":
			return true
		}
	}
	return false
}
