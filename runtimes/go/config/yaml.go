package config

import (
	"errors"
	"io"
	"maps"
	"os"
	"regexp"
	"slices"
	"strconv"

	"gopkg.in/yaml.v3"
)

var decimalInteger = regexp.MustCompile(`^[+-]?[0-9]+$`)

func readYAML(path, source string) (map[string]any, error) {
	file, err := os.Open(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, Diagnostic{Source: source, Message: "could not open configuration file"}
	}
	defer file.Close()

	values := make(map[string]any)
	decoder := yaml.NewDecoder(file)
	var document yaml.Node
	if err := decoder.Decode(&document); errors.Is(err, io.EOF) {
		return values, nil
	} else if err != nil {
		return nil, Diagnostic{Source: source, Message: "invalid YAML"}
	}
	var extra yaml.Node
	if err := decoder.Decode(&extra); !errors.Is(err, io.EOF) {
		return nil, Diagnostic{Source: source, Message: "expected a single YAML document"}
	}
	if len(document.Content) != 1 || document.Content[0].Kind != yaml.MappingNode {
		return nil, Diagnostic{Source: source, Message: "expected a YAML mapping"}
	}
	if err := flatten(values, document.Content[0], ""); err != nil {
		return nil, Diagnostic{Source: source, Message: err.Error()}
	}
	return values, nil
}

func flatten(values map[string]any, node *yaml.Node, prefix string) error {
	if node.Anchor != "" || node.Style&yaml.TaggedStyle != 0 {
		return errors.New("configuration YAML cannot use anchors or explicit tags")
	}
	seen := make(map[string]bool, len(node.Content)/2)
	for index := 0; index < len(node.Content); index += 2 {
		name, value := node.Content[index], node.Content[index+1]
		if name.Anchor != "" || value.Anchor != "" || value.Kind == yaml.AliasNode ||
			name.Style&yaml.TaggedStyle != 0 || value.Style&yaml.TaggedStyle != 0 {
			return errors.New("configuration YAML cannot use anchors, aliases or explicit tags")
		}
		if name.Kind != yaml.ScalarNode || name.Tag != "!!str" || !keyPattern.MatchString(name.Value) {
			return errors.New("invalid YAML configuration key")
		}
		key := joinKey(prefix, name.Value)
		if seen[key] {
			return errors.New("duplicate YAML configuration key")
		}
		seen[key] = true
		if value.Kind == yaml.MappingNode && value.Tag == "!!map" {
			if err := flatten(values, value, key); err != nil {
				return err
			}
			continue
		}
		if _, exists := values[key]; exists {
			return errors.New("duplicate YAML configuration key")
		}
		if value.Kind != yaml.ScalarNode {
			return errors.New("configuration values must be YAML scalars")
		}
		if value.Style == 0 && decimalInteger.MatchString(value.Value) {
			integer, err := strconv.ParseInt(value.Value, 10, 64)
			if err != nil {
				return errors.New("expected an integer within the supported range")
			}
			values[key] = integer
			continue
		}
		switch value.Tag {
		case "!!str":
			values[key] = value.Value
		case "!!bool", "!!null":
			var scalar any
			if err := value.Decode(&scalar); err != nil {
				return errors.New("invalid YAML scalar")
			}
			values[key] = scalar
		default:
			return errors.New("configuration values must be strings, booleans or integers")
		}
	}
	return nil
}

func sortedKeys[V any](values map[string]V) []string { return slices.Sorted(maps.Keys(values)) }

func overlay(target map[string]candidate, layer map[string]any, known map[string]string, source string, strict, parseStrings bool) error {
	assigned := make(map[string]bool, len(layer))
	for _, name := range sortedKeys(layer) {
		canonical, exists := known[name]
		if !exists {
			if strict {
				key := ""
				if keyPattern.MatchString(name) {
					key = name
				}
				return Diagnostic{Key: key, Source: source, Message: "unknown configuration key"}
			}
			continue
		}
		if assigned[canonical] {
			return Diagnostic{Key: canonical, Source: source, Message: "key and alias both set in the same source"}
		}
		assigned[canonical] = true
		target[canonical] = candidate{value: layer[name], source: source, parseStrings: parseStrings}
	}
	return nil
}
