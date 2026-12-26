package declarations

import (
	"fmt"
	"go/ast"
	"go/token"
	"go/types"
	"slices"
	"strings"
)

// GraphError identifies a failed native dependency edge.
type GraphError struct {
	Rule        string
	Position    token.Position
	Chain       []string
	Remediation string
}

func (e *GraphError) Error() string {
	return fmt.Sprintf("%s: %s: %s", e.Position, strings.Join(e.Chain, " → "), e.Remediation)
}

func (r reader) boundaries(module *Module, imports, exports ast.Expr) error {
	if imports != nil {
		literal, ok := r.resolve(imports).(*ast.CompositeLit)
		if !ok {
			return r.fail(imports, "expected a static []string module imports declaration")
		}
		cr := configReader{reader: r, tracked: make(map[types.Object]bool)}
		names, err := cr.strings(literal.Elts)
		if err != nil {
			return err
		}
		seen := make(map[string]bool)
		for index, name := range names {
			if !familyName.MatchString(name) || name == module.Name || seen[name] {
				return r.fail(literal.Elts[index], "invalid or duplicate module import %q", name)
			}
			seen[name] = true
			module.Imports = append(module.Imports, name)
			if module.ImportSources == nil {
				module.ImportSources = make(map[string]token.Position)
			}
			module.ImportSources[name] = r.pos(literal.Elts[index])
		}
		slices.Sort(module.Imports)
	}
	if exports != nil {
		literal, ok := r.resolve(exports).(*ast.CompositeLit)
		if !ok {
			return r.fail(exports, "expected a static []groot.PortRef module exports declaration")
		}
		seen := make(map[string]bool)
		for _, expr := range literal.Elts {
			t, err := r.portType(expr)
			if err != nil {
				return err
			}
			pkg := t.Obj().Pkg().Path()
			if !ownedPort(module.Path, pkg) {
				return r.fail(expr, "module exports must belong to its own port packages")
			}
			if seen[t.String()] {
				return r.fail(expr, "duplicate module port export")
			}
			seen[t.String()] = true
			module.Exports = append(module.Exports, Port{Name: t.Obj().Name(), Package: pkg})
		}
	}
	return nil
}

func ownedPort(module, pkg string) bool {
	return pkg == module+"/ports/inbound" || pkg == module+"/ports/outbound"
}

func validateImports(modules []Module) error {
	byName := make(map[string]Module, len(modules))
	for _, module := range modules {
		byName[module.Name] = module
	}
	state := make(map[string]int, len(modules))
	var chain []string
	var visit func(Module) error
	visit = func(module Module) error {
		switch state[module.Name] {
		case 2:
			return nil

		}
		state[module.Name] = 1
		chain = append(chain, module.Name)
		for _, name := range module.Imports {
			position := module.ImportSources[name]
			if !position.IsValid() {
				position = module.Source
			}
			imported, ok := byName[name]
			if !ok {
				return &GraphError{Rule: "GRT102", Position: position, Chain: append(slices.Clone(chain), name), Remediation: "Declare the missing imported module or remove its import."}
			}
			if state[name] == 1 {
				cycle := append(slices.Clone(chain[slices.Index(chain, name):]), name)
				return &GraphError{Rule: "GRT104", Position: position, Chain: cycle, Remediation: "Remove an edge from the module import cycle or move shared ports into an independent module."}
			}
			if err := visit(imported); err != nil {
				return err
			}
		}
		chain = chain[:len(chain)-1]
		state[module.Name] = 2
		return nil
	}
	for _, module := range modules {
		if err := visit(module); err != nil {
			return err
		}
	}
	return nil
}

func validatePortOwner(module Module, providers []Provider) error {
	for _, provider := range providers {
		for _, port := range provider.Ports {
			if !ownedPort(module.Path, port.Package) {
				return &GraphError{
					Rule: "GRT102", Position: token.Position{Filename: provider.File, Line: provider.Line, Column: provider.Column},
					Chain:       []string{module.Name, provider.Package + "." + provider.Constructor, port.Package + "." + port.Name},
					Remediation: "Bind the port in its owning module. Export the port and import that module where the capability is required.",
				}
			}
		}
	}
	return nil
}
