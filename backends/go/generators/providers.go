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
		for _, family := range m.Families {
			for _, port := range family.Ports {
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
	var out strings.Builder
	out.WriteString("var declaredProviders = wire.NewSet(\n")
	for _, m := range modules {
		for _, p := range m.Providers {
			writeProvider(&out, p, aliases, imports, true)
		}
	}
	out.WriteString(")\n")
	return out.String()
}

func providerAlias(path string, aliases map[string]string, imports *strings.Builder) string {
	if alias := aliases[path]; alias != "" {
		return alias
	}
	alias := fmt.Sprintf("provider%d", len(aliases))
	aliases[path] = alias
	fmt.Fprintf(imports, "%s %q\n", alias, path)
	return alias
}

func writeProvider(out *strings.Builder, p declarations.Provider, aliases map[string]string, imports *strings.Builder, constructor bool) {
	pkg := providerAlias(p.Package, aliases, imports)
	if constructor {
		fmt.Fprintf(out, "%s.%s,\n", pkg, p.Constructor)
	}
	for _, port := range p.Ports {
		fmt.Fprintf(out, "wire.Bind(new(%s.%s),new(*%s.%s)),\n", providerAlias(port.Package, aliases, imports), port.Name, pkg, p.Concrete)
	}
}
