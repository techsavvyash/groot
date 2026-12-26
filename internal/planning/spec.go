// Package planning stages and verifies project generation plans.
package planning

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"regexp"
	"slices"
	"strings"

	"gopkg.in/yaml.v3"
)

type Step struct {
	Kind   string   `json:"kind" yaml:"kind"`
	Target string   `json:"target" yaml:"target"`
	Args   []string `json:"args,omitempty" yaml:"args,omitempty"`
}

type applicationSpec struct {
	Version  int          `yaml:"version"`
	Modules  []moduleSpec `yaml:"modules"`
	Generate []Step       `yaml:"generate"`
}

type moduleSpec struct {
	Name     string        `yaml:"name"`
	Services []serviceSpec `yaml:"services"`
}

type serviceSpec struct {
	Name       string   `yaml:"name"`
	Transports []string `yaml:"transports"`
}

var slug = regexp.MustCompile(`^[a-z][a-z0-9]*(-[a-z][a-z0-9]*)*$`)

// ValidateStep accepts only named generators and arguments intended for that generator.
func ValidateStep(step Step) error {
	module, operation, ok := strings.Cut(step.Target, "/")
	if !ok || !slug.MatchString(module) || !slug.MatchString(operation) {
		return errors.New("expected feature/name using lowercase slugs")
	}
	switch step.Kind {
	case "service", "http", "mcp":
		if len(step.Args) != 0 {
			return fmt.Errorf("%s does not accept generator flags", step.Kind)
		}
	default:
		return fmt.Errorf("unknown generator %q", step.Kind)
	}
	return nil
}

// ParseSpec converts a strict application.yaml document into generation steps.
func ParseSpec(data []byte) ([]Step, error) {
	decoder := yaml.NewDecoder(bytes.NewReader(data))
	decoder.KnownFields(true)
	var spec applicationSpec
	if err := decoder.Decode(&spec); err != nil {
		return nil, errors.New("invalid application.yaml")
	}
	if err := decoder.Decode(&yaml.Node{}); err != io.EOF {
		return nil, errors.New("application.yaml must contain a single document")
	}
	if spec.Version != 1 || len(spec.Modules)+len(spec.Generate) == 0 ||
		(spec.Modules != nil && len(spec.Modules) == 0) || (spec.Generate != nil && len(spec.Generate) == 0) {
		return nil, errors.New("application.yaml requires version 1 and nonempty modules or generate")
	}
	steps := []Step{}
	modules := map[string]bool{}
	for _, module := range spec.Modules {
		if !slug.MatchString(module.Name) || modules[module.Name] || len(module.Services) == 0 {
			return nil, errors.New("application.yaml requires unique module names and nonempty services")
		}
		modules[module.Name] = true
		services := map[string]bool{}
		for _, service := range module.Services {
			if !slug.MatchString(service.Name) || services[service.Name] {
				return nil, errors.New("application.yaml requires unique service names within each module")
			}
			services[service.Name] = true
			target := module.Name + "/" + service.Name
			steps = append(steps, Step{Kind: "service", Target: target})
			seen := map[string]bool{}
			for _, transport := range service.Transports {
				if !slices.Contains([]string{"http", "mcp"}, transport) || seen[transport] {
					return nil, errors.New("transports must contain unique http and mcp values")
				}
				seen[transport] = true
				steps = append(steps, Step{Kind: transport, Target: target})
			}
		}
	}
	steps = append(steps, spec.Generate...)
	seen := map[string]bool{}
	for _, step := range steps {
		if err := ValidateStep(step); err != nil {
			return nil, err
		}
		id := step.Kind + " " + step.Target
		if seen[id] {
			return nil, errors.New("duplicate generation step")
		}
		seen[id] = true
	}
	return steps, nil
}
