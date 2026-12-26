package configtool

import (
	"encoding/json"
	"strconv"
	"strings"

	"github.com/techsavvyash/groot/runtimes/go/config"
)

type schema map[string]any

func objectSchema() schema {
	return schema{"type": "object", "properties": map[string]schema{}, "additionalProperties": false}
}

// Schema returns an editor schema shared by default, environment, and local YAML overlays.
func Schema(definitions []config.Definition) map[string]any {
	root := objectSchema()
	root["$schema"] = "https://json-schema.org/draft/2020-12/schema"
	root["title"] = "Groot configuration overlay"
	for _, def := range definitions {
		node := keySchema(def)
		insertSchema(root, strings.Split(def.Key, "."), node)
		for _, alias := range def.Aliases {
			if !strings.HasPrefix(alias, "GROOT_") {
				insertSchema(root, strings.Split(alias, "."), node)
			}
		}
	}
	return root
}

func insertSchema(object schema, parts []string, leaf schema) {
	properties := object["properties"].(map[string]schema)
	if len(parts) > 1 {
		// YAML supports both dotted keys and nested mappings.
		mergeSchema(properties, strings.Join(parts, "."), leaf)
		name := parts[0]
		current := properties[name]
		switch {
		case current == nil:
			current = objectSchema()
			properties[name] = current
		case current["anyOf"] != nil:
			current = current["anyOf"].([]schema)[0]
		case current["type"] != "object":
			child := objectSchema()
			properties[name] = schema{"anyOf": []schema{child, current}}
			current = child
		}
		insertSchema(current, parts[1:], leaf)
		return
	}
	mergeSchema(properties, parts[0], leaf)
}

func mergeSchema(properties map[string]schema, name string, node schema) {
	if previous := properties[name]; previous != nil && previous["type"] == "object" {
		properties[name] = schema{"anyOf": []schema{previous, node}}
		return
	}
	properties[name] = node
}

func keySchema(def config.Definition) schema {
	property := schema{"type": "string"}
	switch def.Type {
	case "bool":
		property["type"] = "boolean"
	case "int", "int64":
		property["type"] = "integer"
		if def.Min != nil {
			property["minimum"] = *def.Min
		}
		if def.Max != nil {
			property["maximum"] = *def.Max
		}
	case "enum", "provider":
		property["enum"] = def.Values
	}
	if def.Description != "" {
		property["description"] = def.Description
	}
	if def.Sensitive {
		property["writeOnly"] = true
	} else if def.Default != nil {
		property["default"] = yamlDefault(def)
	}
	return property
}

// A decimal string is an exact portable declaration format for an int64.
// YAML represents an effective value for either integer type as an integer.
func yamlDefault(def config.Definition) any {
	if def.Type == "int" || def.Type == "int64" {
		switch value := def.Default.(type) {
		case json.Number:
			number, _ := value.Int64()
			return number
		case string:
			number, _ := strconv.ParseInt(value, 10, 64)
			return number
		}
	}
	return def.Default
}
