package configtool

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"

	"github.com/techsavvyash/groot/runtimes/go/config"
	"gopkg.in/yaml.v3"
)

type Obsolete struct {
	File string `json:"file"`
	Key  string `json:"key"`
}

type SyncResult struct {
	Added    []string   `json:"added"`
	Obsolete []Obsolete `json:"obsolete"`
}

var dottedKey = regexp.MustCompile(`^[a-z][a-z0-9_-]*(\.[a-z][a-z0-9_-]*)*$`)
var environmentFile = regexp.MustCompile(`^[a-z][a-z0-9_-]*\.yaml$`)
var assignment = regexp.MustCompile(`^\s*(?:export\s+)?([A-Za-z_][A-Za-z0-9_]*)\s*=`)

// Sync updates generated configuration files while keeping operator values and comments.
func Sync(root, directory string, definitions []config.Definition) (SyncResult, error) {
	result := SyncResult{Added: []string{}, Obsolete: []Obsolete{}}
	if err := config.ValidateDefinitions(definitions); err != nil {
		return result, err
	}
	dir := filepath.Join(root, directory)
	defaultPath := filepath.Join(dir, "default.yaml")
	contents, document, existing, err := readOverlay(defaultPath)
	if err != nil {
		return result, err
	}
	known := map[string]bool{}
	for _, def := range definitions {
		known[def.Key] = true
		for _, alias := range def.Aliases {
			known[alias] = true
		}
	}
	reportObsolete(&result, "default.yaml", existing, known)
	entries, err := os.ReadDir(dir)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return result, fmt.Errorf("read configuration directory: %w", err)
	}
	for _, file := range entries {
		name := file.Name()
		if file.IsDir() || name == "default.yaml" || !environmentFile.MatchString(name) {
			continue
		}
		_, _, keys, err := readOverlay(filepath.Join(dir, name))
		if err != nil {
			return result, err
		}
		reportObsolete(&result, name, keys, known)
	}

	definitions = slices.Clone(definitions)
	slices.SortFunc(definitions, func(left, right config.Definition) int {
		return strings.Compare(left.Key, right.Key)
	})
	for _, def := range definitions {
		if def.Sensitive || def.Default == nil || existing[def.Key] {
			continue
		}
		if slices.ContainsFunc(def.Aliases, func(alias string) bool { return existing[alias] }) {
			continue
		}
		value := new(yaml.Node)
		if err := value.Encode(yamlDefault(def)); err != nil {
			return result, config.Diagnostic{Key: def.Key, Message: "could not encode default"}
		}
		if addDefault(document, def.Key, value) {
			result.Added = append(result.Added, def.Key)
		}
	}
	slices.SortFunc(result.Obsolete, func(left, right Obsolete) int {
		if left.File != right.File {
			return strings.Compare(left.File, right.File)
		}
		return strings.Compare(left.Key, right.Key)
	})

	nextDefaults := contents
	if len(result.Added) > 0 || contents == nil {
		var encoded bytes.Buffer
		encoder := yaml.NewEncoder(&encoded)
		encoder.SetIndent(2)
		if err := encoder.Encode(document); err != nil {
			return result, errors.New("could not update default.yaml")
		}
		if err := encoder.Close(); err != nil {
			return result, errors.New("could not update default.yaml")
		}
		nextDefaults = encoded.Bytes()
	}
	nextSchema, err := json.MarshalIndent(Schema(definitions), "", "  ")
	if err != nil {
		return result, errors.New("could not encode configuration schema")
	}
	envPath := filepath.Join(root, ".env.example")
	nextEnv, err := updateEnvExample(envPath, definitions)
	if err != nil {
		return result, err
	}
	if err := os.MkdirAll(dir, 0755); err != nil {
		return result, err
	}
	for _, file := range []struct {
		path string
		data []byte
	}{
		{defaultPath, nextDefaults},
		{filepath.Join(dir, "schema.json"), append(nextSchema, '\n')},
		{envPath, nextEnv},
	} {
		if err := replaceIfChanged(file.path, file.data); err != nil {
			return result, err
		}
	}
	return result, nil
}

func readOverlay(path string) ([]byte, *yaml.Node, map[string]bool, error) {
	contents, err := os.ReadFile(path)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return nil, nil, nil, err
	}
	var document yaml.Node
	keys := map[string]bool{}
	source := filepath.Base(path)
	decoder := yaml.NewDecoder(bytes.NewReader(contents))
	err = decoder.Decode(&document)
	if errors.Is(err, io.EOF) {
		// Retain comment-only files when adding their first key.
		root := &yaml.Node{Kind: yaml.MappingNode, Tag: "!!map", HeadComment: strings.TrimSpace(string(contents))}
		return contents, root, keys, nil
	}
	if err != nil {
		return nil, nil, nil, config.Diagnostic{Source: source, Message: "invalid YAML"}
	}
	if err := decoder.Decode(&yaml.Node{}); err != io.EOF {
		return nil, nil, nil, config.Diagnostic{Source: source, Message: "expected a single YAML document"}
	}
	if len(document.Content) != 1 || document.Content[0].Kind != yaml.MappingNode {
		return nil, nil, nil, config.Diagnostic{Source: source, Message: "expected a YAML mapping"}
	}
	if err := collectOverlayKeys(document.Content[0], "", keys); err != nil {
		return nil, nil, nil, config.Diagnostic{Source: source, Message: err.Error()}
	}
	return contents, document.Content[0], keys, nil
}

func collectOverlayKeys(node *yaml.Node, prefix string, keys map[string]bool) error {
	seen := map[string]bool{}
	for i := 0; i < len(node.Content); i += 2 {
		field, value := node.Content[i], node.Content[i+1]
		if field.Kind != yaml.ScalarNode || field.Tag != "!!str" || !dottedKey.MatchString(field.Value) {
			return errors.New("invalid YAML configuration key")
		}
		key := prefix + field.Value
		if seen[key] {
			return errors.New("duplicate YAML configuration key")
		}
		seen[key] = true
		if value.Kind == yaml.MappingNode {
			if err := collectOverlayKeys(value, key+".", keys); err != nil {
				return err
			}
			continue
		}
		if keys[key] {
			return errors.New("duplicate YAML configuration key")
		}
		keys[key] = true
	}
	return nil
}

func reportObsolete(result *SyncResult, file string, keys, known map[string]bool) {
	for key := range keys {
		if !known[key] {
			result.Obsolete = append(result.Obsolete, Obsolete{File: file, Key: key})
		}
	}
}

func addDefault(root *yaml.Node, key string, value *yaml.Node) bool {
	node := root
	parts := strings.Split(key, ".")
	for _, part := range parts[:len(parts)-1] {
		var child *yaml.Node
		for index := 0; index < len(node.Content); index += 2 {
			if node.Content[index].Value == part {
				child = node.Content[index+1]
				break
			}
		}
		if child != nil && child.Kind != yaml.MappingNode {
			// A scalar can share a prefix with another declared key.
			return setMissingYAML(root, key, value)
		}
		if child == nil {
			child = &yaml.Node{Kind: yaml.MappingNode, Tag: "!!map"}
			appendYAML(node, part, child)
		}
		node = child
	}
	last := parts[len(parts)-1]
	for index := 0; index < len(node.Content); index += 2 {
		if node.Content[index].Value == last {
			// The existing mapping occupies this spelling.
			return setMissingYAML(root, key, value)
		}
	}
	appendYAML(node, last, value)
	return true
}

func setMissingYAML(node *yaml.Node, key string, value *yaml.Node) bool {
	for index := 0; index < len(node.Content); index += 2 {
		if node.Content[index].Value == key {
			return false
		}
	}
	appendYAML(node, key, value)
	return true
}

func appendYAML(node *yaml.Node, key string, value *yaml.Node) {
	field := &yaml.Node{Kind: yaml.ScalarNode, Tag: "!!str", Value: key}
	node.Content = append(node.Content, field, value)
}

func updateEnvExample(path string, definitions []config.Definition) ([]byte, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		if !errors.Is(err, os.ErrNotExist) {
			return nil, err
		}
		data = []byte("# Supply values in your deployment environment.\n")
	}
	present := map[string]bool{}
	for _, line := range strings.Split(string(data), "\n") {
		if match := assignment.FindStringSubmatch(line); match != nil {
			present[match[1]] = true
		}
	}
	for _, def := range definitions {
		name := config.EnvironmentKey(def.Key)
		if !present[name] {
			if len(data) > 0 && data[len(data)-1] != '\n' {
				data = append(data, '\n')
			}
			data = append(data, name+"=\n"...)
		}
	}
	return data, nil
}

func replaceIfChanged(path string, data []byte) error {
	info, err := os.Lstat(path)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	mode := os.FileMode(0644)
	if info != nil {
		if !info.Mode().IsRegular() {
			return fmt.Errorf("%s must be a regular file", filepath.Base(path))
		}
		mode = info.Mode().Perm()
		old, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		if bytes.Equal(data, old) {
			return nil
		}
	}
	tmp, err := os.CreateTemp(filepath.Dir(path), ".groot-config-*")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	if _, err := tmp.Write(data); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Chmod(mode); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	return os.Rename(tmp.Name(), path)
}
