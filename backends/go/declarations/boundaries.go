package declarations

import (
	"fmt"
	"go/ast"
	"go/types"
	"slices"
	"strings"
)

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
		case 1:
			index := slices.Index(chain, module.Name)
			return fmt.Errorf("%s: module import cycle %s → %s", module.Source, strings.Join(chain[index:], " → "), module.Name)
		}
		state[module.Name] = 1
		chain = append(chain, module.Name)
		for _, name := range module.Imports {
			imported, ok := byName[name]
			if !ok {
				return fmt.Errorf("%s: imported module %q has no declaration", module.Source, name)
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
				return fmt.Errorf("%s:%d: provider binding must use a port owned by module %s", provider.File, provider.Line, module.Name)
			}
		}
	}
	return nil
}
