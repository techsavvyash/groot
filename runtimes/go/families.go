package groot

import (
	"context"
	"errors"
	"fmt"
	"slices"

	"github.com/techsavvyash/groot/runtimes/go/config"
)

// ProviderFamily chooses a single implementation of all its ports at startup.
type ProviderFamily struct {
	name       string
	ports      []PortRef
	candidates []Provider
	selector   config.Key[string]
}

// Family looks up a declared family by its module-local name. Missing names
// produce an unbound family, rejected during configuration before acquisition.
func (m Module) Family(name string) ProviderFamily {
	for _, family := range m.Families {
		if family.name == name {
			return family
		}
	}
	return ProviderFamily{}
}

func Family(name string) ProviderFamily { return ProviderFamily{name: name} }

func (f ProviderFamily) As(ports ...PortRef) ProviderFamily {
	f.ports = append([]PortRef(nil), ports...)
	return f
}

func (f ProviderFamily) Providers(providers ...Provider) ProviderFamily {
	f.candidates = append([]Provider(nil), providers...)
	return f
}

func (f ProviderFamily) Select(selector config.Key[string]) ProviderFamily {
	f.selector = selector
	return f
}

// SelectedProvider reads a family selection after ConfigureFamilies succeeds.
func SelectedProvider(cfg Config, family ProviderFamily) string {
	return ProviderSelection(Settings(cfg), family)
}

// ProviderSelection reads a family's configured implementation name.
func ProviderSelection(snapshot config.Snapshot, family ProviderFamily) string {
	return family.selector.Get(snapshot)
}

// BuildFailure reports a failed configured constructor without exposing
// deployment values that an implementation may have embedded in its error.
func BuildFailure() error {
	return errors.New("application provider acquisition failed")
}

func (p Provider) Named(name string) Provider {
	p.name = name
	return p
}

func (p Provider) Config(schema *config.Schema) Provider {
	p.schema = schema
	return p
}

// ConfigureFamilies validates all startup selectors and requirements before any
// constructor runs. Required candidate keys apply only to a selected provider.
func ConfigureFamilies(cfg Config, groups []*config.Schema, families ...ProviderFamily) (Config, error) {
	return ConfigureSelectedFamilies(cfg, groups, nil, families...)
}

// ConfigureSelectedFamilies applies credential requirements only for families
// reachable in the selected transport graph.
func ConfigureSelectedFamilies(cfg Config, groups []*config.Schema, selected func(config.Snapshot) ([]ProviderFamily, error), families ...ProviderFamily) (Config, error) {
	uniqueGroups := make(map[*config.Schema]bool)
	var all []config.Declaration
	add := func(group *config.Schema) {
		if group != nil && !uniqueGroups[group] {
			uniqueGroups[group] = true
			all = append(all, group)
		}
	}
	for _, group := range groups {
		add(group)
	}
	for _, family := range families {
		for _, candidate := range family.candidates {
			add(candidate.schema)
		}
	}
	definitions := config.Group("", all...).Definitions()
	if len(definitions) == 0 && len(families) == 0 {
		return cfg, nil
	}
	for _, family := range families {
		selector, ok := family.selector.Name(definitions)
		if !ok {
			return Config{}, errors.New("provider family selector must belong to an application configuration group")
		}
		index := slices.IndexFunc(definitions, func(def config.Definition) bool { return def.Key == selector })
		declared := definitions[index]
		if declared.Type != "provider" || len(declared.Values) != len(family.candidates) {
			return Config{}, fmt.Errorf("%s: selector must declare each candidate name", selector)
		}
		definitions[index].Required = true
		seen := make(map[string]bool, len(family.candidates))
		for _, candidate := range family.candidates {
			if seen[candidate.name] || !slices.Contains(declared.Values, candidate.name) {
				return Config{}, fmt.Errorf("%s: selector and candidate names differ", selector)
			}
			seen[candidate.name] = true
			if candidate.schema == nil {
				continue
			}
			condition := config.Condition{Key: selector, Equals: candidate.name}
			for _, field := range candidate.schema.Definitions() {
				index := slices.IndexFunc(definitions, func(def config.Definition) bool { return def.Key == field.Key })
				def := &definitions[index]
				if !def.Required {
					continue
				}
				if field.Key == selector || (def.When != nil && *def.When != condition) {
					return Config{}, fmt.Errorf("%s: conflicting provider configuration requirement", field.Key)
				}
				def.When = &condition
			}
		}
	}
	ctx := cfg.startup
	if ctx == nil {
		ctx = context.Background()
	}
	options := config.Options{Dir: cfg.configDirectory, Strict: true}
	if selected != nil {
		options.ProviderRequirements = func(snapshot config.Snapshot) (map[string]bool, error) {
			required := make(map[string]bool, len(families))
			for _, family := range families {
				key, _ := family.selector.Name(definitions)
				required[key] = false
			}
			active, err := selected(snapshot)
			if err != nil {
				return nil, err
			}
			for _, family := range active {
				if key, declared := family.selector.Name(definitions); declared {
					required[key] = true
				}
			}
			return required, nil
		}
	}
	store, err := config.Load(ctx, definitions, options)
	if err != nil {
		return Config{}, err
	}
	cfg.settings = store
	return cfg, nil
}
