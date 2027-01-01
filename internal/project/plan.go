package project

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strings"
	"sync"

	"github.com/google/jsonschema-go/jsonschema"
	appspec "github.com/techsavvyash/groot/spec/application/v1"
	"gopkg.in/yaml.v3"
)

var intentSchema = sync.OnceValues(func() (*jsonschema.Resolved, error) {
	var schema jsonschema.Schema
	if err := json.Unmarshal(appspec.Schema, &schema); err != nil {
		return nil, err
	}
	return schema.Resolve(nil)
})

// Use the same public schema as editors. Reject YAML features with no JSON
// equivalent before decoding typed structs, including implicit key merges.
func validateApplicationDocument(data []byte) error {
	invalid := errors.New("invalid application.yaml, expected a version 1 application intent")
	var doc yaml.Node
	decoder := yaml.NewDecoder(bytes.NewReader(data))
	if decoder.Decode(&doc) != nil || decoder.Decode(&yaml.Node{}) != io.EOF || !jsonNode(&doc) {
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

func scalar(value string) *yaml.Node {
	return &yaml.Node{Kind: yaml.ScalarNode, Tag: "!!str", Value: value}
}

func mapping() *yaml.Node { return &yaml.Node{Kind: yaml.MappingNode, Tag: "!!map"} }

func field(node *yaml.Node, name string) *yaml.Node {
	if node.Kind != yaml.MappingNode {
		return nil
	}
	for i := 0; i < len(node.Content); i += 2 {
		if node.Content[i].Value == name {
			return node.Content[i+1]
		}
	}
	return nil
}

func encodeDocument(node *yaml.Node) ([]byte, error) {
	var out bytes.Buffer
	enc := yaml.NewEncoder(&out)
	enc.SetIndent(2)
	if err := enc.Encode(node); err != nil {
		return nil, err
	}
	if err := enc.Close(); err != nil {
		return nil, err
	}
	return out.Bytes(), nil
}

// The version 2 plan embeds the existing application vocabulary. Identity
// belongs to the project header and cannot be overridden inside the plan.
func embeddedPlan(root *yaml.Node, profile Manifest) ([]byte, error) {
	plan := field(root, "plan")
	if plan == nil {
		return nil, nil
	}
	if profile.Version != 2 || plan.Kind != yaml.MappingNode {
		return nil, errors.New("plan requires a version 2 project and a mapping")
	}
	header, doc := mapping(), mapping()
	header.Content = []*yaml.Node{scalar("name"), scalar(profile.Name), scalar("language"), scalar(profile.Language)}
	doc.Content = []*yaml.Node{scalar("version"), {Kind: yaml.ScalarNode, Tag: "!!int", Value: "1"}, scalar("application"), header}
	for i := 0; i < len(plan.Content); i += 2 {
		key, value := plan.Content[i], plan.Content[i+1]
		switch key.Value {
		case "module", "template":
			header.Content = append(header.Content, key, value)
		case "modules", "generate":
			doc.Content = append(doc.Content, key, value)
		default:
			return nil, fmt.Errorf("unknown plan field at line %d", key.Line)
		}
	}
	data, err := encodeDocument(doc)
	if err != nil {
		return nil, err
	}
	if err := validateApplicationDocument(data); err != nil {
		return nil, errors.New("invalid plan, expected module declarations or generation steps")
	}
	return data, nil
}

// PlanInput also accepts a standalone version 1 intent outside a project.
func PlanInput(data []byte) ([]byte, error) {
	var header struct{ Version int }
	if yaml.Unmarshal(data, &header) == nil && header.Version == 2 {
		_, plan, err := ParseDocument(data)
		if err != nil {
			return nil, err
		}
		if plan == nil {
			return nil, errors.New("groot.yaml has no plan. Add a plan or pass a standalone application YAML file")
		}
		return plan, nil
	}
	return data, validateApplicationDocument(data)
}

// Comments on the old identity fields have no matching nodes in plan.
// Keep them beside the plan and move any editor directive to the file header.
func planComments(root *yaml.Node, retired ...*yaml.Node) string {
	const modeline = "# yaml-language-server:"
	const schema = "spec/project/v2/project.schema.json"
	header := &root.Content[0].HeadComment
	upgrade := strings.NewReplacer("spec/project/v1/project.schema.json", schema, "spec/application/v1/application.schema.json", schema)
	lines := strings.Split(*header, "\n")
	for i, line := range lines {
		if strings.HasPrefix(line, modeline) {
			lines[i] = upgrade.Replace(line)
		}
	}
	*header = strings.Join(lines, "\n")
	var notes []string
	for _, node := range retired {
		for _, comments := range []string{node.HeadComment, node.LineComment, node.FootComment} {
			if comments == "" {
				continue
			}
			for line := range strings.SplitSeq(comments, "\n") {
				if strings.HasPrefix(line, modeline) && strings.Contains(line, "spec/application/v1/application.schema.json") {
					if !strings.Contains(*header, modeline) {
						*header = strings.TrimSuffix(upgrade.Replace(line)+"\n"+*header, "\n")
					}
					continue
				}
				notes = append(notes, line)
			}
		}
	}
	return strings.Join(notes, "\n")
}

// WithPlan folds a validated intent into a project document. Preserve the
// original settings, declaration order and comments. A target override can
// rename the project or select a different native backend.
func WithPlan(profile, intent []byte) ([]byte, error) {
	var doc yaml.Node
	if _, _, err := ParseDocument(profile); err != nil {
		return nil, err
	}
	if err := yaml.Unmarshal(profile, &doc); err != nil {
		return nil, err
	}
	root := doc.Content[0]
	field(root, "version").Value = "2"
	if intent == nil {
		planComments(root)
	} else {
		if err := validateApplicationDocument(intent); err != nil {
			return nil, err
		}
		var spec yaml.Node
		if err := yaml.Unmarshal(intent, &spec); err != nil {
			return nil, err
		}
		source := spec.Content[0]
		plan := mapping()
		retired := []*yaml.Node{&spec, source}
		if app := field(source, "application"); app != nil {
			for i := 0; i < len(app.Content); i += 2 {
				k, v := app.Content[i], app.Content[i+1]
				if k.Value == "name" || k.Value == "language" {
					field(root, k.Value).Value = v.Value
					retired = append(retired, k, v)
				} else {
					plan.Content = append(plan.Content, k, v)
				}
			}
		}
		for i := 0; i < len(source.Content); i += 2 {
			k, v := source.Content[i], source.Content[i+1]
			if k.Value == "generate" || k.Value == "modules" {
				plan.Content = append(plan.Content, k, v)
			} else {
				retired = append(retired, k, v)
			}
		}
		if old := field(root, "plan"); old != nil {
			*old = *plan
		} else {
			key := scalar("plan")
			key.HeadComment = planComments(root, retired...)
			root.Content = append(root.Content, key, plan)
		}
	}
	out, err := encodeDocument(&doc)
	if err != nil {
		return nil, err
	}
	_, _, err = ParseDocument(out)
	return out, err
}
