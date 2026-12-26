package declarations

import (
	"path"
	"path/filepath"
	"sort"

	"github.com/techsavvyash/groot/internal/ir"
)

// Graph projects validated Go declarations into the portable IR.
func Graph(modules []Module) (ir.Application, error) {
	result := ir.Application{Version: ir.Version, Language: "go", Modules: []ir.Module{}}
	for _, m := range modules {
		mod := ir.Module{ID: "module:" + m.Name, Providers: []ir.Provider{}}
		for _, p := range m.Providers {
			provider := ir.Provider{
				ID:          "provider:" + m.Name + "/" + p.Concrete,
				Constructor: p.Package + "." + p.Constructor, Scope: "application",
				Source: ir.Location{File: filepath.ToSlash(p.File), Line: p.Line},
			}
			for _, port := range p.Ports {
				id := "port:" + m.Name + "/" + path.Base(port.Package) + "/" + port.Name
				provider.Ports = append(provider.Ports, id)
			}
			sort.Strings(provider.Ports)
			mod.Providers = append(mod.Providers, provider)
		}
		sort.Slice(mod.Providers, func(i, j int) bool { return mod.Providers[i].ID < mod.Providers[j].ID })
		result.Modules = append(result.Modules, mod)
	}
	sort.Slice(result.Modules, func(i, j int) bool { return result.Modules[i].ID < result.Modules[j].ID })
	return result, result.Validate()
}
