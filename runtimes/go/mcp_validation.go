package groot

import (
	"encoding/json"
	"maps"
	"slices"
	"strconv"
	"strings"
	"sync"

	"github.com/google/jsonschema-go/jsonschema"
	"github.com/techsavvyash/groot/runtimes/go/fault"
)

type toolInputValidator struct {
	root  *jsonschema.Resolved
	parts sync.Map // *jsonschema.Schema -> *jsonschema.Resolved
}

func (v *toolInputValidator) validate(value json.RawMessage) (bool, []fault.FieldIssue) {
	args := make(map[string]any)
	if len(value) > 0 && json.Unmarshal(value, &args) != nil {
		// Syntactically valid numbers can exceed float64 before the
		// schema validator sees the field. Recover only declared paths.
		_, paths := v.invalidExactToolIntegers(value)
		return false, fault.FieldIssues(paths)
	}
	if args == nil {
		args = make(map[string]any)
	}
	var input any = args
	if v.root.ApplyDefaults(&input) != nil {
		return false, nil
	}
	invalid, paths := v.invalidExactToolIntegers(value)
	if v.root.Validate(input) != nil {
		budget := 512
		v.invalidFields(v.root.Schema(), input, "", 0, &budget, &paths)
		invalid = true
	}
	return !invalid, fault.FieldIssues(paths)
}

func (v *toolInputValidator) invalidFields(schema *jsonschema.Schema, input any, path string, depth int, budget *int, paths *[]string) {
	if schema == nil || *budget == 0 || depth > 32 || len(*paths) >= 32 {
		return
	}
	*budget -= 1
	if schema.Ref != "" {
		v.invalidFields(v.definition(schema.Ref), input, path, depth+1, budget, paths)
		return
	}
	invalid := false
	if path != "" {
		resolved, found := v.parts.Load(schema)
		if !found {
			part, _ := schema.Resolve(nil)
			resolved, _ = v.parts.LoadOrStore(schema, part)
		}
		if part, _ := resolved.(*jsonschema.Resolved); part != nil {
			invalid = part.Validate(input) != nil
			if !invalid {
				return
			}
		}
	}
	count := len(*paths)
	switch value := input.(type) {
	case map[string]any:
		for _, name := range schema.Required {
			if _, present := value[name]; !present && fault.ValidFieldName(name) {
				addFieldPath(paths, joinProperty(path, name))
			}
		}
		for _, name := range slices.Sorted(maps.Keys(schema.Properties)) {
			if item, present := value[name]; present && fault.ValidFieldName(name) {
				child := joinProperty(path, name)
				if fault.ValidFieldPath(child) {
					v.invalidFields(schema.Properties[name], item, child, depth+1, budget, paths)
				}
			}
		}
	case []any:
		for index, item := range value {
			v.invalidFields(toolItemSchema(schema, index), item, path+"["+strconv.Itoa(index)+"]", depth+1, budget, paths)
			if *budget == 0 || len(*paths) >= 32 {
				break
			}
		}
	}
	for _, branch := range schema.AllOf {
		v.invalidFields(branch, input, path, depth+1, budget, paths)
	}
	if invalid && count == len(*paths) {
		addFieldPath(paths, path)
	}
}

func (v *toolInputValidator) definition(ref string) *jsonschema.Schema {
	prefix, name, ok := strings.Cut(ref, "/")
	if prefix != "#" || !ok {
		return nil
	}
	folder, name, ok := strings.Cut(name, "/")
	if !ok || strings.Contains(name, "/") {
		return nil
	}
	name = strings.NewReplacer("~1", "/", "~0", "~").Replace(name)
	switch folder {
	case "$defs":
		return v.root.Schema().Defs[name]
	case "definitions":
		return v.root.Schema().Definitions[name]
	default:
		return nil
	}
}

func toolItemSchema(schema *jsonschema.Schema, index int) *jsonschema.Schema {
	switch {
	case index < len(schema.PrefixItems):
		return schema.PrefixItems[index]
	case index < len(schema.ItemsArray):
		return schema.ItemsArray[index]
	case schema.ItemsArray != nil:
		return schema.AdditionalItems
	default:
		return schema.Items
	}
}

func joinProperty(path, name string) string {
	if path == "" {
		return name
	}
	return path + "." + name
}

func addFieldPath(paths *[]string, path string) {
	if len(*paths) < 32 && fault.ValidFieldPath(path) && !slices.Contains(*paths, path) {
		*paths = append(*paths, path)
	}
}
