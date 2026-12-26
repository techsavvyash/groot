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

func configuredProviders(path string, features []string, modules []declarations.Module, aliases map[string]string, imports *strings.Builder, legacySets string) (string, error) {
	fmt.Fprintf(imports, "grootConfig %q\n", runtimeModule+"/config")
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

	var code strings.Builder
	if regular {
		code.WriteString(providerSet(modules, aliases, imports))
	}
	const signature = "(cfg groot.Config)(*groot.Runtime,func(),error)"
	fmt.Fprint(&code, "func buildApp"+signature+"{\n")
	fmt.Fprintf(&code, "configured,err:=groot.ConfigureFamilies(cfg,[]*grootConfig.Schema{%s}%s)\n", groups.String(), families.String())
	fmt.Fprintln(&code, "if err!=nil{return nil,nil,err}")
	if len(bindings) == 0 {
		fmt.Fprintln(&code, "build:=buildVariant0")
	} else {
		fmt.Fprintf(imports, "grootErrors %q\n", "errors")
		fmt.Fprintln(&code, "var build func"+signature)
		for index, binding := range bindings {
			fmt.Fprintf(&code, "selection%d:=groot.SelectedProvider(configured,%s)\n", index, binding.expression)
		}
		fmt.Fprintln(&code, "switch{")
		for index, variant := range variants {
			parts := make([]string, len(variant))
			for branch, candidate := range variant {
				parts[branch] = fmt.Sprintf("selection%d==%q", branch, candidate.Name)
			}
			fmt.Fprintf(&code, "case %s: build=buildVariant%d\n", strings.Join(parts, "&&"), index)
		}
		fmt.Fprintln(&code, "default: return nil,nil,grootErrors.New(\"provider selection has no generated branch\")\n}")
	}
	fmt.Fprintln(&code, "rt,cleanup,err:=build(configured)\nif err!=nil{return nil,nil,groot.BuildFailure()}\nreturn rt,cleanup,nil\n}")

	for index, variant := range variants {
		fmt.Fprintf(&code, "func buildVariant%d%s{\n", index, signature)
		fmt.Fprintf(&code, "wire.Build(%swire.NewSet(groot.Settings,\n", legacySets)
		if regular {
			fmt.Fprintln(&code, "declaredProviders,")
		}
		seen := make(map[string]bool)
		for _, candidate := range variant {
			constructor := candidate.Package + "." + candidate.Constructor
			writeProvider(&code, candidate.Provider, aliases, imports, !seen[constructor])
			seen[constructor] = true
		}
		fmt.Fprintln(&code, "),assemble)\nreturn nil,nil,nil\n}")
	}
	return code.String(), nil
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
