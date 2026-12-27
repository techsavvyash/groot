package modelquery

import (
	"reflect"
	"strings"
)

// compareAddressDefaults detects changes to public addresses caused solely by
// startup defaults. Values are deliberately excluded from diagnostics.
func compareAddressDefaults(add func(section, id, change string, breaking bool), before, after Index) {
	for _, node := range before.Graph.Nodes {
		key := ""
		switch node.Section {
		case "routes":
			key = "path"
		case "tools":
			key = "name"
		default:
			continue
		}
		old, next := before.Items[node.ID], after.Items[node.ID]
		if next == nil || !reflect.DeepEqual(old[key], next[key]) {
			continue
		}
		expression, ok := old[key].(map[string]any)
		if !ok {
			continue
		}
		previous, present := addressDefault(expression, before)
		if !present {
			continue
		}
		current, exists := addressDefault(expression, after)
		if !exists {
			add("wire", node.ID, "withdrew default address", true)
		} else if previous != current {
			add("wire", node.ID, "changed default address", true)
		}
	}
}

func addressDefault(expression Record, index Index) (string, bool) {
	switch Text(expression, "kind") {
	case "literal":
		value, ok := expression["value"].(string)
		return value, ok
	case "config":
		definition := index.Items["config:"+Text(expression, "key")]
		if definition == nil || Text(definition, "type") != "string" || Text(definition, "lifecycle") != "startup" || definition["sensitive"] == true {
			return "", false
		}
		value, ok := definition["default"].(string)
		return value, ok
	case "concat":
		parts, ok := expression["parts"].([]any)
		if !ok || len(parts) == 0 {
			return "", false
		}
		var result strings.Builder
		for _, part := range parts {
			nested, ok := part.(map[string]any)
			if !ok {
				return "", false
			}
			value, ok := addressDefault(nested, index)
			if !ok {
				return "", false
			}
			result.WriteString(value)
		}
		return result.String(), true
	}
	return "", false
}
