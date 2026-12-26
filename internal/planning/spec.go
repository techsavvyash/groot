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
	args := step.Args
	switch step.Kind {
	case "module", "config", "errors":
		if !slug.MatchString(step.Target) {
			return errors.New("expected a lowercase feature slug")
		}
		if len(args) == 0 || step.Kind == "module" && validLayout(args) {
			return nil
		}
		return fmt.Errorf("invalid flags for %s", step.Kind)
	}
	module, operation, ok := strings.Cut(step.Target, "/")
	if !ok || !slug.MatchString(module) || !slug.MatchString(operation) {
		return errors.New("expected feature/name using lowercase slugs")
	}
	switch step.Kind {
	case "service":
		if len(args) == 0 {
			return nil
		}
	case "port":
		if len(args) == 1 && (args[0] == "inbound" || args[0] == "outbound") ||
			len(args) == 3 && args[0] == "inbound" && args[1] == "--implementation" && symbolName.MatchString(args[2]) {
			return nil
		}
	case "adapter":
		if validAdapterFlags(args) {
			return nil
		}
	case "error":
		if len(args) == 2 && args[0] == "--kind" && (args[1] == "invalid" || args[1] == "unavailable") {
			return nil
		}
	case "http", "mcp":
		if validTransportFlags(args) {
			return nil
		}
	default:
		return fmt.Errorf("unknown generator %q", step.Kind)
	}
	return fmt.Errorf("invalid flags for %s", step.Kind)
}

func validLayout(args []string) bool {
	return len(args) == 2 && args[0] == "--layout" && (args[1] == "compact" || args[1] == "split")
}

var symbolName = regexp.MustCompile(`^[A-Za-z][A-Za-z0-9]*(?:-[a-z][a-z0-9]*)*$`)

var portName = regexp.MustCompile(`^(?:port:)?[a-zA-Z][a-zA-Z0-9_-]*(/[a-zA-Z][a-zA-Z0-9_-]*)*$`)

func validPort(value string) bool { return portName.MatchString(value) }

func validAdapterFlags(args []string) bool {
	if len(args) < 2 || args[0] != "outbound" {
		return false
	}
	seen := map[string]bool{}
	for len(args) > 1 {
		args = args[1:]
		flag := args[0]
		if seen[flag] {
			return false
		}
		seen[flag] = true
		switch flag {
		case "--implements", "--family":
			if len(args) < 2 {
				return false
			}
			for _, value := range strings.Split(args[1], ",") {
				if !validPort(value) || flag == "--family" && !slug.MatchString(value) {
					return false
				}
			}
			args = args[1:]
		case "--driver":
			if len(args) < 2 || args[1] != "postgres" {
				return false
			}
			args = args[1:]
		case "--bind", "--default":
		default:
			return false
		}
	}
	return (seen["--implements"] || seen["--family"]) && (!seen["--default"] || seen["--family"])
}

func validTransportFlags(args []string) bool {
	controller := false
	for len(args) >= 2 {
		flag, value := args[0], args[1]
		args = args[2:]
		switch flag {
		case "--uses", "--using", "--ports":
			for _, port := range strings.Split(value, ",") {
				if !validPort(port) {
					return false
				}
			}
		case "--controller":
			if controller || !symbolName.MatchString(value) {
				return false
			}
			controller = true
		default:
			return false
		}
	}
	return len(args) == 0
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
		if step.Kind == "port" {
			id += " " + step.Args[0]
		}
		if seen[id] {
			return nil, errors.New("duplicate generation step")
		}
		seen[id] = true
	}
	return steps, nil
}
