package scaffold

import (
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/techsavvyash/groot/backends/go/declarations"
)

const maxProviderVariants = 64

type familyBinding struct {
	declarations.Family
	expression string
}

type nativeBranch struct {
	profile   *injectorProfile
	variant   []declarations.Candidate
	active    []int
	condition string
}

func configuredProviders(path string, features []string, modules []declarations.Module, aliases map[string]string, imports *strings.Builder, profiles []*injectorProfile) (string, error) {
	fmt.Fprintf(imports, "grootConfig %q\n", runtimeModule+"/config")
	fmt.Fprintf(imports, "grootErrors %q\n", "errors")
	var groups, families strings.Builder
	for _, feature := range features {
		name := providerAlias(path+"/internal/"+feature, aliases, imports)
		fmt.Fprintf(&groups, "%s.Config,", name)
	}
	var bindings []familyBinding
	regular := false
	for _, module := range modules {
		regular = regular || len(module.Providers) > 0
		for index, family := range module.Families {
			name := providerAlias(module.Path, aliases, imports)
			expr := fmt.Sprintf("%s.Module.Families[%d]", name, index)
			fmt.Fprintf(&families, ",%s", expr)
			family.Candidates = slices.Clone(family.Candidates)
			slices.SortFunc(family.Candidates, func(left, right declarations.Candidate) int {
				return strings.Compare(left.Name, right.Name)
			})
			bindings = append(bindings, familyBinding{Family: family, expression: expr})
		}
	}
	variants, err := providerVariants(bindings)
	if err != nil {
		return "", err
	}
	branches := buildBranches(modules, bindings, profiles, variants)

	var code strings.Builder
	if regular {
		code.WriteString(providerSet(modules, aliases, imports))
	}
	const signature = "(cfg groot.Config)(*groot.Runtime,func(),error)"
	fmt.Fprintln(&code, "type nativeBranch struct{ build func"+signature+"; families []groot.ProviderFamily }")
	fmt.Fprintln(&code, "func selectBranch(cfg groot.Config,snapshot grootConfig.Snapshot)(nativeBranch,error){")
	fmt.Fprintln(&code, "profile:=groot.ActiveTransports(cfg)")
	used := map[int]bool{}
	for _, branch := range branches {
		for _, active := range branch.active {
			used[active] = true
		}
	}
	for index, binding := range bindings {
		if used[index] {
			fmt.Fprintf(&code, "selection%d:=groot.ProviderSelection(snapshot,%s)\n", index, binding.expression)
		}
	}
	fmt.Fprintln(&code, "switch{")
	for index, branch := range branches {
		fmt.Fprintf(&code, "case %s: return nativeBranch{buildVariant%d, []groot.ProviderFamily{", branch.condition, index)
		for _, active := range branch.active {
			fmt.Fprintf(&code, "%s,", bindings[active].expression)
		}
		fmt.Fprintln(&code, "}},nil")
	}
	fmt.Fprintln(&code, "}")
	fmt.Fprintln(&code, "return nativeBranch{},grootErrors.New(\"required provider selection is missing for the active transport profile\")\n}")

	fmt.Fprintln(&code, "func buildApp"+signature+"{")
	fmt.Fprintf(&code, "configured, err:=groot.ConfigureSelectedFamilies(cfg,[]*grootConfig.Schema{%s},func(snapshot grootConfig.Snapshot)([]groot.ProviderFamily,error){selected,err:=selectBranch(cfg,snapshot);return selected.families,err}%s)\n", groups.String(), families.String())
	fmt.Fprintln(&code, "if err!=nil{return nil,nil,err}")
	fmt.Fprintln(&code, "selected,err:=selectBranch(configured,groot.Settings(configured))\nif err!=nil{return nil,nil,err}")
	fmt.Fprintln(&code, "rt,cleanup,err:=selected.build(configured)\nif err!=nil{return nil,nil,groot.BuildFailure()}\nreturn rt,cleanup,nil\n}")

	for index, branch := range branches {
		fmt.Fprintf(&code, "func buildVariant%d%s{\n", index, signature)
		fmt.Fprintf(&code, "wire.Build(%swire.NewSet(groot.Settings,\n", branch.profile.providers.String())
		if regular {
			fmt.Fprintln(&code, "declaredProviders,")
		}
		seen := make(map[string]bool)
		for _, active := range branch.active {
			candidate := branch.variant[active]
			constructor := candidate.Package + "." + candidate.Constructor
			writeProvider(&code, candidate.Provider, aliases, imports, !seen[constructor])
			seen[constructor] = true
		}
		fmt.Fprintf(&code, "),%s)\nreturn nil,nil,nil\n}\n", branch.profile.assembler)
	}
	return code.String(), nil
}

func buildBranches(modules []declarations.Module, families []familyBinding, profiles []*injectorProfile, variants [][]declarations.Candidate) []nativeBranch {
	var branches []nativeBranch
	for _, profile := range profiles {
		seen := make(map[string]bool)
		for _, variant := range variants {
			active := activeFamilies(modules, families, profile, variant)
			conditions := make([]string, 0, len(active)+1)
			profileMatches := make([]string, 0, len(profile.profiles))
			for _, name := range profile.profiles {
				profileMatches = append(profileMatches, "profile=="+name)
			}
			conditions = append(conditions, "("+strings.Join(profileMatches, "||")+")")
			for _, index := range active {
				conditions = append(conditions, fmt.Sprintf("selection%d==%q", index, variant[index].Name))
			}
			condition := strings.Join(conditions, "&&")
			if !seen[condition] {
				seen[condition] = true
				branches = append(branches, nativeBranch{profile: profile, variant: variant, active: active, condition: condition})
			}
		}
	}
	return branches
}

func activeFamilies(modules []declarations.Module, families []familyBinding, profile *injectorProfile, variant []declarations.Candidate) []int {
	if profile.legacy {
		active := make([]int, len(families))
		for i := range active {
			active[i] = i
		}
		return active
	}
	typedProviders := make(map[declarations.NativeDependency]declarations.Provider)
	familyIndex := make(map[declarations.NativeDependency]int)
	bind := func(p declarations.Provider) {
		typedProviders[declarations.NativeDependency{Package: p.Package, Name: p.Concrete, Pointer: true}] = p
		for _, port := range p.Ports {
			typedProviders[declarations.NativeDependency{Package: port.Package, Name: port.Name}] = p
		}
	}
	for _, module := range modules {
		for _, provider := range module.Providers {
			bind(provider)
		}
	}
	for index, family := range families {
		chosen := variant[index]
		familyIndex[declarations.NativeDependency{Package: chosen.Package, Name: chosen.Concrete, Pointer: true}] = index
		for _, port := range family.Ports {
			familyIndex[declarations.NativeDependency{Package: port.Package, Name: port.Name}] = index
		}
	}
	visited := make(map[declarations.NativeDependency]bool)
	active := make(map[int]bool)
	var visit func(declarations.NativeDependency)
	visit = func(dep declarations.NativeDependency) {
		if visited[dep] {
			return
		}
		visited[dep] = true
		provider := typedProviders[dep]
		if index, found := familyIndex[dep]; found {
			active[index] = true
			provider = variant[index].Provider
		}
		for _, input := range provider.Dependencies {
			visit(input)
		}
	}
	for _, port := range profile.roots {
		visit(declarations.NativeDependency{Package: port.Package, Name: port.Name})
	}
	result := make([]int, 0, len(active))
	for index := range families {
		if active[index] {
			result = append(result, index)
		}
	}
	return result
}

func providerVariants(bindings []familyBinding) ([][]declarations.Candidate, error) {
	var variants [][]declarations.Candidate
	choices := make([]declarations.Candidate, 0, len(bindings))
	selected := make(map[string]string, len(bindings))

	var visit func(int) bool
	visit = func(index int) bool {
		if index == len(bindings) {
			variants = append(variants, slices.Clone(choices))
			return len(variants) <= maxProviderVariants
		}
		binding := bindings[index]
		fixed, fixedSelection := selected[binding.SelectorKey]
		for _, candidate := range binding.Candidates {
			if fixedSelection && fixed != candidate.Name {
				continue
			}
			selected[binding.SelectorKey] = candidate.Name
			choices = append(choices, candidate)
			if !visit(index + 1) {
				return false
			}
			choices = choices[:len(choices)-1]
		}
		if !fixedSelection {
			delete(selected, binding.SelectorKey)
		}
		return true
	}
	if !visit(0) {
		return nil, fmt.Errorf("provider families produce more than %d startup combinations; reduce independent selectors or candidate lists", maxProviderVariants)
	}
	if len(variants) == 0 {
		return nil, errors.New("provider families have no compatible startup combinations")
	}
	return variants, nil
}
