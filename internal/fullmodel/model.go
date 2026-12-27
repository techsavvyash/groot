// Package fullmodel assembles the IR 2.0 projection from static backend facts
// and module-owned model declarations.
package fullmodel

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"sync"

	"github.com/google/jsonschema-go/jsonschema"
	"github.com/techsavvyash/groot/internal/filetree"
	"github.com/techsavvyash/groot/internal/irjson"
	"github.com/techsavvyash/groot/runtimes/go/config"
	spec "github.com/techsavvyash/groot/spec/ir/v2"
	"gopkg.in/yaml.v3"
)

type row = map[string]any

var sections = []string{
	"modules", "ports", "providers", "requirements", "bindings", "families",
	"configuration", "types", "operations", "hosts", "routes", "tools", "errors",
	"events", "workflows", "storage", "links", "telemetry", "diagnostics",
}

var authoredSections = []string{"types", "operations", "events", "workflows", "storage", "errors", "telemetry", "links"}

var resolveSchema = sync.OnceValues(func() (*jsonschema.Resolved, error) {
	var schema jsonschema.Schema
	if err := json.Unmarshal(spec.ApplicationSchema, &schema); err != nil {
		return nil, err
	}
	return schema.Resolve(nil)
})

// ValidateNativeIdentity checks optional headers even when a command only
// consumes native diagnostics. Omitted headers come from the project.
func ValidateNativeIdentity(model map[string]any, name, language string) error {
	for _, header := range []struct{ key, value string }{
		{"irVersion", "2.0"}, {"name", name}, {"language", language},
	} {
		if given, present := model[header.key]; present && given != header.value {
			return fmt.Errorf("native IR 2.0 response has conflicting %s", header.key)
		}
	}
	return nil
}

// Build projects portable sections and checks both JSON shape and semantic references.
func Build(root, name, language string, native map[string]any, definitions []config.Definition) (map[string]any, error) {
	if err := config.ValidateDefinitions(definitions); err != nil {
		return nil, err
	}
	model, err := normalize(native)
	if err != nil {
		return nil, errors.New("invalid native IR 2.0 response")
	}
	if model == nil {
		model = row{}
	}
	if err := rejectNativeGuards(model); err != nil {
		return nil, err
	}
	if err := ValidateNativeIdentity(model, name, language); err != nil {
		return nil, err
	}
	model["irVersion"], model["name"], model["language"] = "2.0", name, language
	if definitions == nil {
		definitions = []config.Definition{}
	}
	// The configuration reader owns this section. A backend replaying a full
	// snapshot may repeat it, but conflicting declarations must not disappear.
	if supplied, present := model["configuration"]; present {
		expected, err := normalize(row{"configuration": definitions})
		if err != nil || !reflect.DeepEqual(supplied, expected["configuration"]) {
			return nil, errors.New("native IR 2.0 response has conflicting configuration")
		}
	}
	model["configuration"] = definitions
	explicitIncomplete := map[string]bool{}
	if values, ok := model["incomplete"]; ok {
		list, ok := values.([]any)
		if !ok {
			return nil, errors.New("invalid native IR 2.0 incomplete list")
		}
		for _, value := range list {
			section, ok := value.(string)
			if !ok || !slices.Contains(sections, section) || section == "diagnostics" || explicitIncomplete[section] {
				return nil, errors.New("invalid native IR 2.0 incomplete section")
			}
			explicitIncomplete[section] = true
		}
	}
	missing := map[string]bool{}
	for _, section := range sections {
		if value, present := model[section]; !present {
			model[section] = []any{}
			missing[section] = true
		} else if value == nil {
			return nil, fmt.Errorf("invalid null native IR 2.0 section %s", section)
		}
	}
	nativeWorkflowInventoryComplete := !slices.ContainsFunc([]string{"hosts", "routes", "tools", "operations"}, func(section string) bool {
		return missing[section] || explicitIncomplete[section]
	})
	coverage := make(coverageClaims)
	if err := addAuthored(root, language, model, missing, coverage); err != nil {
		return nil, err
	}
	coverage.resolve(model, missing, explicitIncomplete, nativeWorkflowInventoryComplete)
	projectRuntimeTelemetry(model)
	incomplete := []string{}
	for _, section := range sections {
		if section != "diagnostics" && (missing[section] || explicitIncomplete[section]) {
			incomplete = append(incomplete, section)
		}
		if section != "configuration" {
			sortSection(model, section)
		}
	}
	slices.Sort(incomplete)
	model["incomplete"] = incomplete
	model, err = normalize(model)
	if err != nil {
		return nil, err
	}
	if err := lowerWorkflowGuards(model); err != nil {
		return nil, err
	}
	if err := validate(model); err != nil {
		return nil, err
	}
	return model, nil
}

// Normalize converts numbers and records to the portable in-memory representation.
func Normalize(input map[string]any) (map[string]any, error) {
	return normalize(input)
}

func normalize(input row) (row, error) {
	data, err := json.Marshal(input)
	if err != nil {
		return nil, err
	}
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.UseNumber()
	var model row
	if err := decoder.Decode(&model); err != nil {
		return nil, err
	}
	value, err := normalizeNumbers(model)
	if err != nil {
		return nil, err
	}
	return value.(map[string]any), nil
}

func normalizeNumbers(value any) (any, error) {
	switch typed := value.(type) {
	case map[string]any:
		for key, item := range typed {
			normalized, err := normalizeNumbers(item)
			if err != nil {
				return nil, err
			}
			typed[key] = normalized
		}
	case []any:
		for index, item := range typed {
			normalized, err := normalizeNumbers(item)
			if err != nil {
				return nil, err
			}
			typed[index] = normalized
		}
	case json.Number:
		return irjson.NormalizeNumber(typed)
	}
	return value, nil
}

func sortSection(model row, section string) {
	list, ok := model[section].([]any)
	if !ok {
		return
	}
	field := "id"
	if section == "bindings" {
		field = "requirementId"
	}
	slices.SortStableFunc(list, func(left, right any) int {
		l, _ := left.(row)
		r, _ := right.(row)
		return strings.Compare(text(l, field), text(r, field))
	})
}

func addAuthored(dir, language string, model row, missing map[string]bool, coverage coverageClaims) error {
	root, err := os.OpenRoot(dir)
	if err != nil {
		return err
	}
	defer root.Close()
	base := "internal"
	if language == "typescript" {
		base = "src/modules"
	}
	if err := filetree.CheckDirectory(root, base); err != nil {
		return err
	}
	directory, err := root.Open(base)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	defer directory.Close()
	modules, err := directory.ReadDir(-1)
	if err != nil {
		return err
	}
	slices.SortFunc(modules, func(a, b os.DirEntry) int { return strings.Compare(a.Name(), b.Name()) })
	for _, module := range modules {
		if !module.IsDir() {
			continue
		}
		path := filepath.Join(base, module.Name(), "groot.model.yaml")
		file, err := filetree.Read(root, path)
		if err != nil {
			return err
		}
		if !file.Exists() {
			continue
		}
		if err := mergeAuthored(model, file.Data, filepath.ToSlash(path), module.Name(), missing, coverage); err != nil {
			return fmt.Errorf("%s: %w", path, err)
		}
	}
	return nil
}

func mergeAuthored(model row, data []byte, path, owner string, missing map[string]bool, coverage coverageClaims) error {
	decoder := yaml.NewDecoder(bytes.NewReader(data))
	var document yaml.Node
	if err := decoder.Decode(&document); err != nil || len(document.Content) != 1 || document.Content[0].Kind != yaml.MappingNode {
		return errors.New("expected an authored model mapping")
	}
	if err := decoder.Decode(&yaml.Node{}); err != io.EOF {
		return errors.New("expected a single YAML document")
	}
	value, err := authoredValue(document.Content[0], 0)
	if err != nil {
		return err
	}
	authored := value.(row)
	if authored["version"] != 2 && authored["version"] != int64(2) {
		return errors.New("authored model version must be 2")
	}
	delete(authored, "version")
	if claimed, present := authored["covers"]; present {
		if err := coverage.record(model, authored, owner, claimed); err != nil {
			return err
		}
		delete(authored, "covers")
	}
	for key := range authored {
		if !slices.Contains(authoredSections, key) {
			return errors.New("unsupported authored model section")
		}
	}
	for _, section := range authoredSections {
		items, present := authored[section]
		if !present {
			continue
		}
		list, ok := items.([]any)
		if !ok {
			return fmt.Errorf("%s must be a list", section)
		}
		native, ok := model[section].([]any)
		if !ok {
			return fmt.Errorf("invalid native section %s", section)
		}
		seen := map[string]bool{}
		for index, item := range list {
			fields, ok := item.(row)
			if !ok || text(fields, "id") == "" {
				return fmt.Errorf("%s requires records with identifiers", section)
			}
			id := text(fields, "id")
			if seen[id] {
				return fmt.Errorf("duplicate authored identifier %s", id)
			}
			seen[id] = true
			if moduleID, present := fields["moduleId"]; present && moduleID != "module:"+owner {
				return fmt.Errorf("%s must belong to module:%s", id, owner)
			}
			if existing := find(native, id); existing != nil {
				if section != "operations" || text(existing, "moduleId") != "module:"+owner {
					return fmt.Errorf("authored model conflicts with %s", id)
				}
				if err := enrichOperation(existing, fields); err != nil {
					return fmt.Errorf("%s: %w", id, err)
				}
				continue
			}
			if _, present := fields["source"]; present {
				return errors.New("authored source locations are assigned by Groot")
			}
			if evidence, present := fields["evidence"]; present && evidence != "declared" {
				return errors.New("authored model evidence must be declared")
			}
			node := itemNode(document.Content[0], section, index)
			fields["source"] = row{"file": path, "line": node.Line}
			fields["evidence"] = "declared"
			// Fields and steps describe the declaration itself. A migration's
			// source, on the other hand, names a separate SQL asset.
			nested := map[string]string{"types": "fields", "workflows": "steps"}[section]
			if nested != "" {
				for position, child := range rows(fields, nested) {
					if _, supplied := child["source"]; supplied {
						return fmt.Errorf("%s: nested source locations are assigned by Groot", id)
					}
					if _, supplied := child["evidence"]; supplied {
						return fmt.Errorf("%s: nested evidence is assigned by Groot", id)
					}
					child["source"] = row{"file": path, "line": itemNode(node, nested, position).Line}
				}
			}
			native = append(native, fields)
		}
		model[section] = native
		if !slices.Contains(coverageSections, section) {
			delete(missing, section)
		}
	}
	return nil
}

func itemNode(root *yaml.Node, section string, index int) *yaml.Node {
	for i := 0; i+1 < len(root.Content); i += 2 {
		if root.Content[i].Value == section {
			items := root.Content[i+1].Content
			if index < len(items) {
				return items[index]
			}
		}
	}
	return root
}

// Decode the JSON-compatible YAML subset directly from the syntax tree.
// Decoding a whole mapping into interface{} first would round decimal tokens
// before the IR can reject or normalize them.
func authoredValue(node *yaml.Node, depth int) (any, error) {
	invalid := func() (any, error) { return nil, fmt.Errorf("invalid YAML model value at line %d", node.Line) }
	if node.Anchor != "" || depth >= irjson.MaxDepth && node.Kind != yaml.ScalarNode {
		return invalid()
	}
	switch node.Kind {
	case yaml.MappingNode:
		if node.Tag != "!!map" {
			return invalid()
		}
		mapping := make(row, len(node.Content)/2)
		for i := 0; i < len(node.Content); i += 2 {
			key := node.Content[i]
			if key.Kind != yaml.ScalarNode || key.Tag != "!!str" || key.Anchor != "" {
				return invalid()
			}
			if _, exists := mapping[key.Value]; exists {
				return nil, fmt.Errorf("duplicate YAML model key at line %d", key.Line)
			}
			value, err := authoredValue(node.Content[i+1], depth+1)
			if err != nil {
				return nil, err
			}
			mapping[key.Value] = value
		}
		return mapping, nil
	case yaml.SequenceNode:
		if node.Tag != "!!seq" {
			return invalid()
		}
		items := make([]any, len(node.Content))
		for i, child := range node.Content {
			value, err := authoredValue(child, depth+1)
			if err != nil {
				return nil, err
			}
			items[i] = value
		}
		return items, nil
	case yaml.ScalarNode:
		switch node.Tag {
		case "!!str":
			// yaml.v3 silently tags overflowing plain numerals as strings.
			// An explicitly quoted token is intentional and stays a string.
			if node.Style == 0 && irjson.IsDecimal(node.Value) {
				return nil, fmt.Errorf("unrepresentable plain number at line %d, quote exact decimal bounds", node.Line)
			}
			return node.Value, nil
		case "!!float":
			raw := strings.ReplaceAll(node.Value, "_", "")
			value, err := irjson.NormalizeNumber(json.Number(raw))
			if err != nil {
				return nil, fmt.Errorf("invalid or lossy number at line %d, quote exact decimal bounds", node.Line)
			}
			return value, nil
		case "!!int", "!!bool", "!!null":
			var value any
			if err := node.Decode(&value); err != nil {
				return invalid()
			}
			return value, nil
		}
	}
	return invalid()
}

func enrichOperation(existing, authored row) error {
	for _, key := range slices.Sorted(maps.Keys(authored)) {
		value := authored[key]
		if key == "source" || key == "evidence" {
			return errors.New("native source and evidence are owned by the backend")
		}
		if current, ok := existing[key]; ok {
			if key == "kind" && current == "operation" && (value == "command" || value == "query") {
				existing[key] = value
				continue
			}
			first, _ := json.Marshal(current)
			second, _ := json.Marshal(value)
			if !bytes.Equal(first, second) {
				return fmt.Errorf("authored %s conflicts with native data", key)
			}
			continue
		}
		existing[key] = value
	}
	return nil
}

func find(rows []any, id string) row {
	for _, entry := range rows {
		value, _ := entry.(row)
		if text(value, "id") == id {
			return value
		}
	}
	return nil
}

func text(fields row, key string) string {
	value, _ := fields[key].(string)
	return value
}
