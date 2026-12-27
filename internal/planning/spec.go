// Package planning stages and verifies project generation plans.
package planning

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"regexp"
	"slices"
	"strings"
	"sync"

	"github.com/google/jsonschema-go/jsonschema"
	scaffold "github.com/techsavvyash/groot/backends/go/generators"
	"github.com/techsavvyash/groot/runtimes/go/transport"
	appspec "github.com/techsavvyash/groot/spec/application/v1"
	"golang.org/x/mod/module"
	"gopkg.in/yaml.v3"
)

type Step struct {
	Kind   string   `json:"kind" yaml:"kind"`
	Target string   `json:"target" yaml:"target"`
	Args   []string `json:"args,omitempty" yaml:"args,omitempty"`
}

// Application describes the optional project root of a declarative plan.
type Application struct {
	Name     string `yaml:"name"`
	Language string `yaml:"language"`
	Module   string `yaml:"module,omitempty"`
	Template string `yaml:"template,omitempty"`
}

// Validate also applies to an effective target selected at the command line.
func (app Application) Validate() error {
	if !validSlug(app.Name) {
		return errors.New("application name must be a lowercase slug of at most 64 characters")
	}
	if app.Language != "go" && app.Language != "typescript" {
		return errors.New("application language must be go or typescript")
	}
	if app.Module != "" && (app.Language != "go" || module.CheckPath(app.Module) != nil) {
		return errors.New("application module must be a valid module path for a Go project")
	}
	if app.Template != "" && !validSlug(app.Template) {
		return errors.New("application template must be a lowercase slug of at most 64 characters")
	}
	return nil
}

// WithTarget records the effective project identity while preserving the
// reviewed declarations, including additional operations on a starter.
func WithTarget(data []byte, app Application) ([]byte, error) {
	if err := app.Validate(); err != nil {
		return nil, err
	}
	if app.Language == "go" && app.Module == "" {
		app.Module = "example.com/" + app.Name
	}
	var doc yaml.Node
	if err := yaml.Unmarshal(data, &doc); err != nil {
		return nil, err
	}
	if len(doc.Content) == 1 && doc.Content[0].Kind == yaml.MappingNode {
		pairs := doc.Content[0].Content
		for i := 0; i+1 < len(pairs); i += 2 {
			if pairs[i].Value == "application" {
				if err := pairs[i+1].Encode(app); err != nil {
					return nil, err
				}
				var result bytes.Buffer
				encoder := yaml.NewEncoder(&result)
				encoder.SetIndent(2)
				if err := encoder.Encode(&doc); err != nil {
					return nil, err
				}
				if err := encoder.Close(); err != nil {
					return nil, err
				}
				return result.Bytes(), nil
			}
		}
	}
	return nil, errors.New("expected a project application declaration")
}

// Spec contains the same ordered native steps for new and existing projects.
type Spec struct {
	Application *Application
	Steps       []Step
}

type applicationSpec struct {
	Version     int          `yaml:"version"`
	Application *Application `yaml:"application"`
	Modules     []moduleSpec `yaml:"modules"`
	Generate    []Step       `yaml:"generate"`
}

type moduleSpec struct {
	Name       string         `yaml:"name"`
	Layout     string         `yaml:"layout"`
	Services   []serviceSpec  `yaml:"services"`
	Ports      portsSpec      `yaml:"ports"`
	Adapters   []adapterSpec  `yaml:"adapters"`
	Transports transportsSpec `yaml:"transports"`
}

type serviceSpec struct {
	Name       string   `yaml:"name"`
	Requires   []string `yaml:"requires"`
	Transports []string `yaml:"transports"`
}

var slug = regexp.MustCompile(`^[a-z][a-z0-9]*(-[a-z][a-z0-9]*)*$`)

func validSlug(s string) bool {
	return len(s) <= 64 && slug.MatchString(s)
}

// ValidateStep accepts only named generators and arguments intended for that generator.
func ValidateStep(step Step) error {
	args := step.Args
	switch step.Kind {
	case "module", "config", "errors":
		if !validSlug(step.Target) {
			return errors.New("expected a lowercase feature slug")
		}
		if len(args) == 0 || step.Kind == "module" && validLayout(args) {
			return nil
		}
		return fmt.Errorf("invalid flags for %s", step.Kind)
	}
	module, operation, ok := strings.Cut(step.Target, "/")
	if !ok || !validSlug(module) || !validSlug(operation) {
		return errors.New("expected feature/name using lowercase slugs")
	}
	switch step.Kind {
	case "service":
		if len(args) == 0 || len(args) == 2 && args[0] == "--requires" && validRequirements(args[1]) {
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
		if _, _, err := scaffold.ParseErrorArgs(args); err == nil {
			return nil
		}
	case "http", "mcp":
		if validTransportFlags(step.Kind, args) {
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
			if len(args) < 2 || flag == "--family" && !validSlug(args[1]) {
				return false
			}
			for _, value := range strings.Split(args[1], ",") {
				if !validPort(value) {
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
	return (seen["--implements"] || seen["--family"]) && (!seen["--default"] || seen["--family"]) && !(seen["--family"] && seen["--bind"])
}

var requiredPort = regexp.MustCompile(`^[A-Z][a-zA-Z0-9_]*$`)
var pathPart = regexp.MustCompile(`^[A-Za-z0-9._~-]+$`)
var mcpToolName = regexp.MustCompile(`^[A-Za-z0-9_.-]{1,128}$`)

func validRequirements(names string) bool {
	seen := map[string]bool{}
	for _, name := range strings.Split(names, ",") {
		if !requiredPort.MatchString(name) || seen[name] {
			return false
		}
		seen[name] = true
	}
	return true
}

// Echo handlers accept a literal address. Parameters require native DTOs.
func validPath(value string) bool {
	if value == "/" {
		return true
	}
	if !strings.HasPrefix(value, "/") || len(value) > 512 || transport.ReservedPath(value) {
		return false
	}
	for _, part := range strings.Split(value[1:], "/") {
		if !pathPart.MatchString(part) || part == "." || part == ".." {
			return false
		}
	}
	return true
}

func validTransportFlags(kind string, args []string) bool {
	seen := map[string]bool{}
	for len(args) >= 2 {
		flag, value := args[0], args[1]
		args = args[2:]
		if seen[flag] && flag != "--uses" && flag != "--using" && flag != "--ports" {
			return false
		}
		seen[flag] = true
		switch flag {
		case "--uses", "--using", "--ports":
			for _, port := range strings.Split(value, ",") {
				if !validPort(port) {
					return false
				}
			}
		case "--controller":
			if !symbolName.MatchString(value) {
				return false
			}
		case "--method":
			if kind != "http" || !slices.Contains([]string{"GET", "POST", "PUT", "PATCH", "DELETE"}, value) {
				return false
			}
		case "--path":
			if kind != "http" || !validPath(value) {
				return false
			}
		case "--name":
			if kind != "mcp" || !mcpToolName.MatchString(value) {
				return false
			}
		default:
			return false
		}
	}
	return len(args) == 0
}

// ParseSpec converts a strict application.yaml document into generation steps.
func ParseSpec(data []byte) ([]Step, error) {
	spec, err := ParseApplication(data)
	return spec.Steps, err
}

var intentSchema = sync.OnceValues(func() (*jsonschema.Resolved, error) {
	var schema jsonschema.Schema
	if err := json.Unmarshal(appspec.Schema, &schema); err != nil {
		return nil, err
	}
	return schema.Resolve(nil)
})

// ParseApplication validates the public contract before YAML can coerce e.g.
// numbers into service names. Only the selected native generators see values.
func ParseApplication(data []byte) (Spec, error) {
	if err := validateApplicationDocument(data); err != nil {
		return Spec{}, err
	}
	decoder := yaml.NewDecoder(bytes.NewReader(data))
	decoder.KnownFields(true)
	var spec applicationSpec
	if err := decoder.Decode(&spec); err != nil {
		return Spec{}, errors.New("invalid application.yaml")
	}
	if err := decoder.Decode(&yaml.Node{}); err != io.EOF {
		return Spec{}, errors.New("application.yaml must contain a single document")
	}
	if spec.Application != nil {
		if err := spec.Application.Validate(); err != nil {
			return Spec{}, err
		}
	}
	steps, err := spec.steps()
	return Spec{Application: spec.Application, Steps: steps}, err
}

func (spec applicationSpec) steps() ([]Step, error) {
	if spec.Version != 1 || len(spec.Modules)+len(spec.Generate) == 0 ||
		(spec.Modules != nil && len(spec.Modules) == 0) || (spec.Generate != nil && len(spec.Generate) == 0) {
		return nil, errors.New("application.yaml requires version 1 and nonempty modules or generate")
	}
	steps := []Step{}
	modules := map[string]bool{}
	for _, module := range spec.Modules {
		if !validSlug(module.Name) || modules[module.Name] || len(module.Services) == 0 {
			return nil, errors.New("application.yaml requires unique module names and nonempty services")
		}
		modules[module.Name] = true
		prefix := module.Name + "/"
		steps = append(steps, module.dependencies()...)
		services := map[string]bool{}
		for _, service := range module.Services {
			if !validSlug(service.Name) || services[service.Name] {
				return nil, errors.New("application.yaml requires unique service names within each module")
			}
			services[service.Name] = true
			target := module.Name + "/" + service.Name
			step := Step{Kind: "service", Target: target}
			if len(service.Requires) != 0 {
				step.Args = []string{"--requires", symbols(service.Requires)}
			}
			steps = append(steps, step)
		}
		for _, port := range module.Ports.Inbound {
			step := Step{Kind: "port", Target: prefix + port.Name, Args: []string{"inbound"}}
			if port.Implementation != "" {
				step.Args = append(step.Args, "--implementation", symbols([]string{port.Implementation}))
			}
			steps = append(steps, step)
		}
		for _, service := range module.Services {
			target := prefix + service.Name
			seen := map[string]bool{}
			for _, transport := range service.Transports {
				if !slices.Contains([]string{"http", "mcp"}, transport) || seen[transport] {
					return nil, errors.New("transports must contain unique http and mcp values")
				}
				seen[transport] = true
				steps = append(steps, Step{Kind: transport, Target: target})
			}
		}
		steps = append(steps, module.registrations()...)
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
