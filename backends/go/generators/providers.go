package scaffold

import (
	"fmt"
	"path"
	"strings"
	"unicode"
	"unicode/utf8"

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

func sourceAlias(pkg, label string, aliases map[string]string, imports *strings.Builder) string {
	if alias := aliases[pkg]; alias != "" {
		return alias
	}
	for {
		conflict := false
		for _, existing := range aliases {
			if existing == label {
				conflict = true
				break
			}
		}
		if !conflict {
			break
		}
		label += "Pkg"
	}
	aliases[pkg] = label
	fmt.Fprintf(imports, "%s %q\n", label, pkg)
	return label
}

func providerAlias(pkg string, aliases map[string]string, imports *strings.Builder) string {
	if alias := aliases[pkg]; alias != "" {
		return alias
	}
	label := "pkg"
	if _, sub, ok := strings.Cut(pkg, "/internal/"); ok {
		feature, rest, _ := strings.Cut(sub, "/")
		if namePattern.MatchString(feature) {
			if rest == "" {
				return sourceAlias(pkg, "feature"+title(feature), aliases, imports)
			}
			label = lowerTitle(feature)
		}
	}
	for _, part := range strings.FieldsFunc(path.Base(pkg), func(r rune) bool { return !unicode.IsLetter(r) && !unicode.IsDigit(r) }) {
		r, size := utf8.DecodeRuneInString(part)
		label += string(unicode.ToUpper(r)) + part[size:]
	}
	return sourceAlias(pkg, label, aliases, imports)
}

func lowerTitle(name string) string {
	t := title(name)
	return strings.ToLower(t[:1]) + t[1:]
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
