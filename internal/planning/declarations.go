package planning

import (
	"encoding/json"
	"errors"
	"strings"

	"gopkg.in/yaml.v3"
)

// Use the same public schema as editors. Reject YAML features with no JSON
// equivalent before decoding typed structs, including implicit key merges.
func validateApplicationDocument(data []byte) error {
	invalid := errors.New("invalid application.yaml, expected a version 1 application intent")
	var doc yaml.Node
	if err := yaml.Unmarshal(data, &doc); err != nil || !jsonNode(&doc) {
		return invalid
	}
	var raw any
	if err := doc.Decode(&raw); err != nil {
		return invalid
	}
	normalized, err := json.Marshal(raw)
	if err != nil || json.Unmarshal(normalized, &raw) != nil {
		return invalid
	}
	schema, err := intentSchema()
	if err != nil {
		return err
	}
	if schema.Validate(raw) != nil {
		return invalid
	}
	return nil
}

func jsonNode(n *yaml.Node) bool {
	if n.Anchor != "" || n.Kind == yaml.AliasNode {
		return false
	}
	switch n.Kind {
	case yaml.DocumentNode:
		if len(n.Content) != 1 {
			return false
		}
	case yaml.MappingNode:
		if n.ShortTag() != "!!map" {
			return false
		}
	case yaml.SequenceNode:
		if n.ShortTag() != "!!seq" {
			return false
		}
	case yaml.ScalarNode:
		switch n.ShortTag() {
		case "!!str", "!!int", "!!float", "!!bool", "!!null":
			return true
		default:
			return false
		}
	default:
		return false
	}
	for i, child := range n.Content {
		if n.Kind == yaml.MappingNode && i%2 == 0 && child.ShortTag() != "!!str" || !jsonNode(child) {
			return false
		}
	}
	return true
}

type outboundPort struct {
	Name string `yaml:"name"`
}
type inboundPort struct {
	Name           string `yaml:"name"`
	Implementation string `yaml:"implementation"`
}
type portsSpec struct {
	Outbound []outboundPort `yaml:"outbound"`
	Inbound  []inboundPort  `yaml:"inbound"`
}
type names []string

func (n *names) UnmarshalYAML(node *yaml.Node) error {
	if node.Kind == yaml.ScalarNode && node.ShortTag() == "!!str" {
		*n = names{node.Value}
		return nil
	}
	return node.Decode((*[]string)(n))
}

type adapterSpec struct {
	Name       string `yaml:"name"`
	Implements names  `yaml:"implements"`
	Driver     string `yaml:"driver"`
	Bind       *bool  `yaml:"bind"`
	Family     string `yaml:"family"`
	Default    bool   `yaml:"default"`
}
type transportsSpec struct {
	HTTP []registration `yaml:"http"`
	MCP  []registration `yaml:"mcp"`
}
type registration struct {
	Operation  string   `yaml:"operation"`
	Method     string   `yaml:"method"`
	Path       string   `yaml:"path"`
	Name       string   `yaml:"name"`
	Controller string   `yaml:"controller"`
	Uses       []string `yaml:"uses"`
}

func symbols(slugs []string) string {
	var values []string
	for _, slug := range slugs {
		var value strings.Builder
		for _, part := range strings.Split(slug, "-") {
			if part != "" {
				value.WriteString(strings.ToUpper(part[:1]))
				value.WriteString(part[1:])
			}
		}
		values = append(values, value.String())
	}
	return strings.Join(values, ",")
}

func (m moduleSpec) dependencies() []Step {
	if m.Layout == "" && len(m.Ports.Outbound) == 0 && len(m.Adapters) == 0 {
		return nil
	}
	create := Step{Kind: "module", Target: m.Name}
	if m.Layout != "" {
		create.Args = []string{"--layout", m.Layout}
	}
	steps := []Step{create}
	for _, port := range m.Ports.Outbound {
		steps = append(steps, Step{Kind: "port", Target: m.Name + "/" + port.Name, Args: []string{"outbound"}})
	}
	for _, a := range m.Adapters {
		args := []string{"outbound", "--implements", symbols(a.Implements)}
		if a.Family != "" {
			args = append(args, "--family", a.Family)
			if a.Default {
				args = append(args, "--default")
			}
		} else if a.Bind == nil || *a.Bind {
			args = append(args, "--bind")
		}
		if a.Driver != "" {
			args = append(args, "--driver", a.Driver)
		}
		steps = append(steps, Step{Kind: "adapter", Target: m.Name + "/" + a.Name, Args: args})
	}
	return steps
}

func (m moduleSpec) registrations() []Step {
	var result []Step
	for _, group := range []struct {
		kind string
		ops  []registration
	}{{"http", m.Transports.HTTP}, {"mcp", m.Transports.MCP}} {
		for _, op := range group.ops {
			s := Step{Kind: group.kind, Target: m.Name + "/" + op.Operation}
			if len(op.Uses) != 0 {
				s.Args = append(s.Args, "--uses", symbols(op.Uses))
			}
			if op.Controller != "" {
				s.Args = append(s.Args, "--controller", symbols([]string{op.Controller}))
			}
			if op.Method != "" {
				s.Args = append(s.Args, "--method", op.Method)
			}
			if op.Path != "" {
				s.Args = append(s.Args, "--path", op.Path)
			}
			if op.Name != "" {
				s.Args = append(s.Args, "--name", op.Name)
			}
			result = append(result, s)
		}
	}
	return result
}
