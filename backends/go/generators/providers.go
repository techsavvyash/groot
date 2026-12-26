package scaffold

import (
	"fmt"
	"strings"

	"github.com/techsavvyash/groot/backends/go/declarations"
)

func inboundPorts(modules []declarations.Module, path string) map[string]bool {
	ports := map[string]bool{}
	for _, m := range modules {
		for _, p := range m.Providers {
			for _, port := range p.Ports {
				if port.Package == path {
					ports[port.Name] = true
				}
			}
		}
	}
	return ports
}

// Supply a single set so Wire can follow dependencies across features and
// prune providers that are not reachable from a registered handler.
func providerSet(modules []declarations.Module, aliases map[string]string, imports *strings.Builder) string {
	alias := func(path string) string {
		if a := aliases[path]; a != "" {
			return a
		}
		a := fmt.Sprintf("provider%d", len(aliases))
		aliases[path] = a
		fmt.Fprintf(imports, "%s %q\n", a, path)
		return a
	}
	var out strings.Builder
	out.WriteString("var declaredProviders = wire.NewSet(\n")
	for _, m := range modules {
		for _, p := range m.Providers {
			pkg := alias(p.Package)
			fmt.Fprintf(&out, "%s.%s,\n", pkg, p.Constructor)
			for _, port := range p.Ports {
				fmt.Fprintf(&out, "wire.Bind(new(%s.%s),new(*%s.%s)),\n", alias(port.Package), port.Name, pkg, p.Concrete)
			}
		}
	}
	out.WriteString(")\n")
	return out.String()
}
