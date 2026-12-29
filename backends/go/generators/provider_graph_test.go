package scaffold

import (
	"fmt"
	"go/format"
	"slices"
	"strings"
	"testing"

	"github.com/techsavvyash/groot/backends/go/declarations"
)

// Twelve binary selectors used to demand 4,096 graphs before transport
// selection. The emitted work should track declarations and edges instead.
func TestProviderGraphDoesNotExpandCombinations(t *testing.T) {
	const path = "example.com/shop"
	mod := declarations.Module{Name: "stock", Path: path + "/internal/stock", NamedFamilyLookup: true}
	transports := injectorProfiles()
	for i := range 12 {
		name := fmt.Sprintf("store%d", i)
		port := declarations.Port{Name: title(name), Package: mod.Path + "/ports/inbound"}
		f := declarations.Family{Name: name, SelectorKey: "stock." + name + ".provider", Ports: []declarations.Port{port}}
		for _, option := range []string{"memory", "postgres"} {
			typ := title(name) + title(option)
			f.Candidates = append(f.Candidates, declarations.Candidate{Name: option, Provider: declarations.Provider{
				Package: mod.Path + "/adapters/outbound/" + name, Concrete: typ, Constructor: "New" + typ,
			}})
		}
		mod.Families = append(mod.Families, f)
		transports.combined.roots = append(transports.combined.roots, port)
		host := transports.http
		if i%2 == 1 {
			host = transports.mcp
		}
		host.roots = append(host.roots, port)
	}
	profiles := transports.planned()
	generate := func() string {
		var imports strings.Builder
		code, err := plannedProviders(path, []string{"stock"}, []declarations.Module{mod}, map[string]string{}, &imports, profiles)
		must(t, err)
		data, err := format.Source([]byte("package main\nimport(\n" + imports.String() + ")\n" + code))
		must(t, err)
		return string(data)
	}
	graph := generate()
	if strings.Count(graph, "wire.Build(") != 1 || strings.Contains(graph, "buildVariant") || strings.Contains(graph, ".Families[") ||
		strings.Count(graph, "func provideStock") != 24 || strings.Count(graph, "func selectStock") != 12 ||
		strings.Count(graph, "groot.ProviderSelection(") != 12 {
		t.Fatal("expected one Wire graph, one selector per family and one gate per constructor")
	}
	for i := range mod.Families {
		c := mod.Families[i].Candidates
		c[0], c[1] = c[1], c[0]
	}
	slices.Reverse(mod.Families)
	if generate() != graph {
		t.Fatal("candidate order changed the generated graph")
	}
}
