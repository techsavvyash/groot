package scaffold

import (
	"fmt"
	"slices"
	"strings"

	"github.com/techsavvyash/groot/backends/go/declarations"
)

// The Wire graph contains one vertex per constructor. The startup plan marks
// reachable vertices before Wire opens a resource. A family selects an edge,
// never a copy of the graph. This also keeps shared dependencies shared.
type providerGraph struct {
	aliases   map[string]string
	imports   *strings.Builder
	providers []*plannedProvider
	families  []familyBinding
	owner     map[declarations.NativeDependency]string
	symbols   map[string]bool
}

type plannedProvider struct {
	declarations.Provider
	symbol  string
	wrapped bool
	regular bool
}

type familyBinding struct {
	declarations.Family
	symbol, expression string
	choices            []*plannedProvider
}

func portType(p declarations.Port) declarations.NativeDependency {
	return declarations.NativeDependency{Package: p.Package, Name: p.Name}
}

func concreteType(p declarations.Provider) declarations.NativeDependency {
	return declarations.NativeDependency{Package: p.Package, Name: p.Concrete, Pointer: true}
}

func (g *providerGraph) native(t declarations.NativeDependency) string {
	pkg := providerAlias(t.Package, g.aliases, g.imports)
	if t.Pointer {
		pkg = "*" + pkg
	}
	return pkg + "." + t.Name
}

func (g *providerGraph) symbol(name string) string {
	id := name
	for g.symbols[id] {
		id += "Provider"
	}
	g.symbols[id] = true
	return id
}

func (g *providerGraph) collect(modules []declarations.Module) error {
	constructors := map[string]*plannedProvider{}
	concrete := map[declarations.NativeDependency]*plannedProvider{}
	add := func(label string, p declarations.Provider, regular bool) *plannedProvider {
		key := p.Package + "." + p.Constructor
		if existing := constructors[key]; existing != nil {
			return existing
		}
		node := &plannedProvider{Provider: p, symbol: g.symbol(label), regular: regular}
		constructors[key] = node
		g.providers = append(g.providers, node)
		id := concreteType(p)
		if prior := concrete[id]; prior != nil {
			// Distinct constructors may return the same native type. Give
			// their outputs distinct Wire keys without wrapping the port.
			node.wrapped = true
			if !prior.regular {
				prior.wrapped = true
				delete(g.owner, id)
			}
		} else {
			concrete[id] = node
			g.owner[id] = node.symbol
		}
		if regular {
			for _, port := range p.Ports {
				g.owner[portType(port)] = node.symbol
			}
		}
		return node
	}
	for _, m := range modules {
		for _, p := range m.Providers {
			if prior := concrete[concreteType(p)]; prior != nil && prior.Constructor != p.Constructor {
				return fmt.Errorf("%s: constructors %s and %s both provide *%s", p.Package, prior.Constructor, p.Constructor, p.Concrete)
			}
			add(title(m.Name)+strings.TrimPrefix(p.Constructor, "New"), p, true)
		}
	}
	for _, m := range modules {
		order := make([]int, len(m.Families))
		for i := range order {
			order[i] = i
		}
		slices.SortFunc(order, func(a, b int) int { return strings.Compare(m.Families[a].Name, m.Families[b].Name) })
		for _, i := range order {
			f := m.Families[i]
			f.Candidates = slices.Clone(f.Candidates)
			slices.SortFunc(f.Candidates, func(a, b declarations.Candidate) int { return strings.Compare(a.Name, b.Name) })
			pkg := providerAlias(m.Path, g.aliases, g.imports)
			ref := fmt.Sprintf("%s.Module.Family(%q)", pkg, f.Name)
			if !m.NamedFamilyLookup {
				ref = fmt.Sprintf("%s.Module.Families[%d]", pkg, i)
			}
			binding := familyBinding{Family: f, symbol: g.symbol(title(m.Name) + title(f.Name)), expression: ref}
			for _, port := range f.Ports {
				g.owner[portType(port)] = binding.symbol
			}
			for _, c := range f.Candidates {
				binding.choices = append(binding.choices, add(binding.symbol+title(c.Name), c.Provider, false))
			}
			g.families = append(g.families, binding)
		}
	}
	for _, p := range g.providers {
		if p.ParameterCount != len(p.Dependencies) {
			return fmt.Errorf("%s.%s: use named constructor inputs for a declared provider", p.Package, p.Constructor)
		}
	}
	return nil
}

func plannedProviders(path string, features []string, modules []declarations.Module, aliases map[string]string, imports *strings.Builder, profiles []*injectorProfile) (string, error) {
	var groups, code, set strings.Builder
	aliases[runtimeModule] = "groot"
	if len(features) > 0 {
		sourceAlias(runtimeModule+"/config", "grootConfig", aliases, imports)
		set.WriteString("groot.Settings,\n")
		for _, feature := range features {
			fmt.Fprintf(&groups, "%s.Config,", providerAlias(path+"/internal/"+feature, aliases, imports))
		}
	}
	g := providerGraph{aliases: aliases, imports: imports, owner: map[declarations.NativeDependency]string{}, symbols: map[string]bool{}}
	if err := g.collect(modules); err != nil {
		return "", err
	}
	g.writePlan(&code, profiles)
	for _, p := range g.providers {
		g.writeConstructor(&code, &set, p)
	}
	for _, f := range g.families {
		g.writeFamily(&code, &set, f)
	}
	fmt.Fprintln(&code, "var declaredProviders=wire.NewSet(\n"+set.String()+")")
	g.writeBuild(&code, groups.String(), profiles)
	return code.String(), nil
}

func (g *providerGraph) writeBuild(code *strings.Builder, groups string, profiles []*injectorProfile) {
	const signature = "(*groot.Runtime,func(),error)"
	fmt.Fprintln(code, "func buildApp(cfg groot.Config)"+signature+"{")
	if groups == "" {
		fmt.Fprintln(code, "return injectServices(cfg,planProviders(cfg))")
	} else {
		if len(g.families) == 0 {
			fmt.Fprintf(code, "configured,err:=groot.Configure(cfg,%s)\n", groups)
		} else {
			fmt.Fprintf(code, "configured,err:=groot.ConfigureSelectedFamilies(cfg,[]*grootConfig.Schema{%s},func(snapshot grootConfig.Snapshot)([]groot.ProviderFamily,error){return planProviders(cfg,snapshot).families,nil}", groups)
			for _, f := range g.families {
				fmt.Fprintf(code, ",family%s", f.symbol)
			}
			fmt.Fprintln(code, ")")
		}
		fmt.Fprintln(code, "if err!=nil{return nil,nil,err}")
		if len(g.families) == 0 {
			fmt.Fprintln(code, "plan:=planProviders(configured)")
		} else {
			fmt.Fprintln(code, "plan:=planProviders(configured,groot.Settings(configured))")
		}
		if len(profiles) > 1 {
			fmt.Fprintln(code, "var rt *groot.Runtime;var cleanup func()\nswitch groot.ActiveTransports(configured){")
			for _, profile := range profiles {
				fmt.Fprintf(code, "case %s:rt,cleanup,err=inject%s(configured,plan)\n", strings.Join(profile.profiles, ","), profile.name)
			}
			fmt.Fprintln(code, "}")
		} else {
			fmt.Fprintln(code, "rt,cleanup,err:=injectServices(configured,plan)")
		}
		fmt.Fprintln(code, "if err!=nil{return nil,nil,groot.BuildFailure()}\nreturn rt,cleanup,nil")
	}
	fmt.Fprintln(code, "}")
	for _, profile := range profiles {
		name := "Services"
		if len(profiles) > 1 {
			name = profile.name
		}
		fmt.Fprintf(code, "func inject%s(cfg groot.Config,plan *providerPlan)%s{wire.Build(%sdeclaredProviders,%s); return nil,nil,nil}\n", name, signature, profile.providers.String(), profile.assembler)
	}
}

func (g *providerGraph) writePlan(code *strings.Builder, profiles []*injectorProfile) {
	for _, f := range g.families {
		fmt.Fprintf(code, "var family%s = %s\n", f.symbol, f.expression)
	}
	fmt.Fprintln(code, "// The startup plan marks only constructors needed by enabled transports.")
	fmt.Fprintln(code, "// Wire may visit an inactive provider, but it never opens that resource.")
	fmt.Fprintln(code, "type providerPlan struct {")
	if len(g.families) > 0 {
		fmt.Fprintln(code, "families []groot.ProviderFamily\nsnapshot grootConfig.Snapshot")
	}
	for _, p := range g.providers {
		fmt.Fprintf(code, "use%s bool\n", p.symbol)
	}
	for _, f := range g.families {
		fmt.Fprintf(code, "choice%s string\n", f.symbol)
	}
	fmt.Fprintln(code, "}")
	if len(g.families) == 0 {
		fmt.Fprintln(code, "func planProviders(cfg groot.Config)*providerPlan{plan:=&providerPlan{}")
	} else {
		fmt.Fprintln(code, "func planProviders(cfg groot.Config,snapshot grootConfig.Snapshot)*providerPlan{plan:=&providerPlan{snapshot:snapshot}")
	}
	needs := map[string][]string{}
	for _, p := range g.providers {
		for _, dep := range p.Dependencies {
			if owner := g.owner[dep]; owner != "" && !slices.Contains(needs[p.symbol], owner) {
				needs[p.symbol] = append(needs[p.symbol], owner)
			}
		}
	}
	// Mark a leaf directly; only shared subgraphs need a traversal method.
	mark := map[string]string{}
	for _, p := range g.providers {
		mark[p.symbol] = "plan.use" + p.symbol + "=true"
		if len(needs[p.symbol]) > 0 {
			mark[p.symbol] = "plan.need" + p.symbol + "()"
		}
	}
	for _, f := range g.families {
		mark[f.symbol] = "plan.need" + f.symbol + "()"
	}
	// Legacy provider sets are opaque. Preserve their transport boundary and
	// let Wire prune providers they do not depend on.
	for _, profile := range profiles {
		if profile.legacy {
			fmt.Fprintf(code, "switch groot.ActiveTransports(cfg){case %s:\n", strings.Join(profile.profiles, ","))
			for _, p := range g.providers {
				if p.regular {
					fmt.Fprintln(code, mark[p.symbol])
				}
			}
			for _, f := range g.families {
				fmt.Fprintln(code, mark[f.symbol])
			}
			fmt.Fprintln(code, "}")
		}
	}
	g.writeRoots(code, profiles[0], mark)
	fmt.Fprintln(code, "return plan\n}")
	for _, p := range g.providers {
		if len(needs[p.symbol]) == 0 {
			continue
		}
		fmt.Fprintf(code, "func(plan *providerPlan) need%s(){if plan.use%s{return};plan.use%s=true\n", p.symbol, p.symbol, p.symbol)
		for _, dep := range needs[p.symbol] {
			fmt.Fprintln(code, mark[dep])
		}
		fmt.Fprintln(code, "}")
	}
	for _, f := range g.families {
		fmt.Fprintf(code, "func(plan *providerPlan) need%s(){if plan.choice%s!=\"\"{return}\n", f.symbol, f.symbol)
		fmt.Fprintf(code, "plan.families=append(plan.families,family%s)\n", f.symbol)
		if len(f.Candidates) == 1 {
			fmt.Fprintf(code, "plan.choice%s=%q\n%s\n", f.symbol, f.Candidates[0].Name, mark[f.choices[0].symbol])
		} else {
			fmt.Fprintf(code, "plan.choice%s=groot.ProviderSelection(plan.snapshot,family%s)\nswitch plan.choice%s{\n", f.symbol, f.symbol, f.symbol)
			for i, c := range f.Candidates {
				fmt.Fprintf(code, "case %q:%s\n", c.Name, mark[f.choices[i].symbol])
			}
			fmt.Fprintln(code, "}")
		}
		fmt.Fprintln(code, "}")
	}
}

// Collapse all ports on the same service into one reachability check.
func (g *providerGraph) writeRoots(code *strings.Builder, p *injectorProfile, mark map[string]string) {
	var order []string
	roots := map[string]string{}
	for _, port := range p.roots {
		id := g.owner[portType(port)]
		if id == "" {
			continue
		}
		test := p.enabled(port)
		if prev, ok := roots[id]; !ok {
			order = append(order, id)
		} else if prev != test {
			test = "groot.ActiveTransports(cfg)!=groot.ProfileNone"
		}
		roots[id] = test
	}
	for _, id := range order {
		fmt.Fprintf(code, "if %s{%s}\n", roots[id], mark[id])
	}
}

// Each gate has the native constructor's signature plus the plan. Wire owns
// dependency ordering, sharing and unwinding. It may call a closed gate, but
// the constructor behind it never runs and the cleanup is a no-op.
func (g *providerGraph) writeConstructor(code, set *strings.Builder, p *plannedProvider) {
	result := g.native(concreteType(p.Provider))
	if p.wrapped {
		fmt.Fprintf(code, "type result%s struct{value %s}\n", p.symbol, result)
		result = "*result" + p.symbol
	}
	fmt.Fprintf(code, "func provide%s(plan *providerPlan", p.symbol)
	var args []string
	for _, t := range p.Dependencies {
		arg := "dep" + t.Name
		for slices.Contains(args, arg) {
			arg += "Input"
		}
		args = append(args, arg)
		fmt.Fprintf(code, ",%s %s", arg, g.native(t))
	}
	types, empty, values := result, "nil", "value"
	if p.Cleanup {
		types += ",func()"
		empty += ",func(){}"
		values += ",release"
	}
	if p.Fallible {
		types += ",error"
		empty += ",nil"
		values += ",err"
	}
	fmt.Fprintf(code, ")(%s){if !plan.use%s{return %s}\n", types, p.symbol, empty)
	call := fmt.Sprintf("%s.%s(%s)", g.aliases[p.Package], p.Constructor, strings.Join(args, ","))
	if p.wrapped {
		fmt.Fprintf(code, "%s:=%s\nreturn &result%s{value}%s\n", values, call, p.symbol, strings.TrimPrefix(values, "value"))
	} else {
		fmt.Fprintln(code, "return "+call)
	}
	fmt.Fprintln(code, "}")
	fmt.Fprintf(set, "provide%s,\n", p.symbol)
	if p.regular {
		writeProvider(set, p.Provider, g.aliases, g.imports, false)
	}
}

// Select once for the family and project the same object onto each port.
func (g *providerGraph) writeFamily(code, set *strings.Builder, f familyBinding) {
	result := g.native(portType(f.Ports[0]))
	if len(f.Ports) > 1 {
		result = "ports" + f.symbol
		fmt.Fprintf(code, "type %s interface{\n", result)
		for _, port := range f.Ports {
			fmt.Fprintln(code, g.native(portType(port)))
		}
		fmt.Fprintln(code, "}")
		for _, port := range f.Ports {
			name := "bind" + f.symbol + title(g.aliases[port.Package]) + port.Name
			fmt.Fprintf(code, "func %s(selected %s)%s{return selected}\n", name, result, g.native(portType(port)))
			fmt.Fprintf(set, "%s,\n", name)
		}
	}
	fmt.Fprintf(code, "func select%s(plan *providerPlan", f.symbol)
	seen := map[*plannedProvider]bool{}
	for _, p := range f.choices {
		if seen[p] {
			continue
		}
		seen[p] = true
		input := g.native(concreteType(p.Provider))
		if p.wrapped {
			input = "*result" + p.symbol
		}
		fmt.Fprintf(code, ",candidate%s %s", p.symbol, input)
	}
	value := func(p *plannedProvider) string {
		result := "candidate" + p.symbol
		if p.wrapped {
			result += ".value"
		}
		return result
	}
	if len(f.choices) == 1 {
		fmt.Fprintf(code, ")%s{if plan.choice%s==\"\"{return nil};return %s}\n", result, f.symbol, value(f.choices[0]))
	} else {
		fmt.Fprintf(code, ")%s{switch plan.choice%s{\n", result, f.symbol)
		for i, c := range f.Candidates {
			fmt.Fprintf(code, "case %q:return %s\n", c.Name, value(f.choices[i]))
		}
		fmt.Fprintln(code, "}\nreturn nil\n}")
	}
	fmt.Fprintf(set, "select%s,\n", f.symbol)
}
