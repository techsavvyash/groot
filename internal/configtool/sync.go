package configtool

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"

	"github.com/techsavvyash/groot/internal/filetree"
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
	tree, err := os.OpenRoot(root)
	if err != nil {
		return result, err
	}
	defer tree.Close()
	if err := filetree.CheckDirectory(tree, directory); err != nil {
		return result, err
	}
	dir := filepath.Clean(directory)
	defaultPath := filepath.Join(dir, "default.yaml")
	defaultFile, document, existing, err := readOverlay(tree, defaultPath)
	contents := defaultFile.Data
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
	entries, err := fs.ReadDir(tree.FS(), dir)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return result, fmt.Errorf("read configuration directory: %w", err)
	}
	for _, file := range entries {
		name := file.Name()
		if file.IsDir() || name == "default.yaml" || !environmentFile.MatchString(name) {
			continue
		}
		_, _, keys, err := readOverlay(tree, filepath.Join(dir, name))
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
	envPath := ".env.example"
	envFile, err := filetree.Read(tree, envPath)
	if err != nil {
		return result, err
	}
	nextEnv := updateEnvExample(envFile, definitions)
	schemaPath := filepath.Join(dir, "schema.json")
	schemaFile, err := filetree.Read(tree, schemaPath)
	if err != nil {
		return result, err
	}
	return result, filetree.Apply(tree, []filetree.Change{
		change(defaultPath, defaultFile, nextDefaults),
		change(schemaPath, schemaFile, append(nextSchema, '\n')),
		change(envPath, envFile, nextEnv),
	})
}

func change(path string, old filetree.File, data []byte) filetree.Change {
	mode := os.FileMode(0644)
	if old.Exists() {
		mode = old.Mode.Perm()
	}
	return filetree.Change{Path: path, Old: old, New: filetree.ExistingFile(data, mode)}
}

func readOverlay(tree *os.Root, path string) (filetree.File, *yaml.Node, map[string]bool, error) {
	file, err := filetree.Read(tree, path)
	if err != nil {
		return filetree.File{}, nil, nil, err
	}
	contents := file.Data
	var document yaml.Node
	keys := map[string]bool{}
	source := filepath.Base(path)
	decoder := yaml.NewDecoder(bytes.NewReader(contents))
	err = decoder.Decode(&document)
	if errors.Is(err, io.EOF) {
		// Retain comment-only files when adding their first key.
		root := &yaml.Node{Kind: yaml.MappingNode, Tag: "!!map", HeadComment: strings.TrimSpace(string(contents))}
		return file, root, keys, nil
	}
	if err != nil {
		return filetree.File{}, nil, nil, config.Diagnostic{Source: source, Message: "invalid YAML"}
	}
	if err := decoder.Decode(&yaml.Node{}); err != io.EOF {
		return filetree.File{}, nil, nil, config.Diagnostic{Source: source, Message: "expected a single YAML document"}
	}
	if len(document.Content) != 1 || document.Content[0].Kind != yaml.MappingNode {
		return filetree.File{}, nil, nil, config.Diagnostic{Source: source, Message: "expected a YAML mapping"}
	}
	if err := collectOverlayKeys(document.Content[0], "", keys); err != nil {
		return filetree.File{}, nil, nil, config.Diagnostic{Source: source, Message: err.Error()}
	}
	return file, document.Content[0], keys, nil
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

func updateEnvExample(file filetree.File, definitions []config.Definition) []byte {
	data := bytes.Clone(file.Data)
	if !file.Exists() {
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
	return data
}
