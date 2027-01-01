// Package project reads Groot's project manifest and recognizes legacy projects.
package project

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"strings"

	"gopkg.in/yaml.v3"
)

// Manifest contains tooling preferences, independent of deployment configuration.
type Manifest struct {
	Version    int        `yaml:"version"`
	Name       string     `yaml:"name"`
	Language   string     `yaml:"language"`
	Transports Transports `yaml:"transports"`
	Generators Generators `yaml:"generators"`
	Config     Config     `yaml:"config"`
	Legacy     bool       `yaml:"-"`
}

type Transports struct {
	HTTP Transport `yaml:"http"`
	MCP  Transport `yaml:"mcp"`
}

type Transport struct {
	Enabled bool `yaml:"enabled"`
}

type Generators struct {
	Module Module `yaml:"module"`
}

type Module struct {
	Layout string `yaml:"layout"`
}

type Config struct {
	Directory string `yaml:"directory"`
	Format    string `yaml:"format"`
}

var slug = regexp.MustCompile(`^[a-z][a-z0-9]*(-[a-z][a-z0-9]*)*$`)

// Default builds the manifest for a new project.
func Default(name, language string) Manifest {
	layout := "split"
	if language == "typescript" {
		layout = "compact"
	}
	return Manifest{
		Version:    2,
		Name:       name,
		Language:   language,
		Transports: Transports{HTTP: Transport{Enabled: true}, MCP: Transport{Enabled: true}},
		Generators: Generators{Module: Module{Layout: layout}},
		Config:     Config{Directory: "config", Format: "yaml"},
	}
}

var scalarTags = map[string]string{
	"version":                  "!!int",
	"name":                     "!!str",
	"language":                 "!!str",
	"transports.http.enabled":  "!!bool",
	"transports.mcp.enabled":   "!!bool",
	"generators.module.layout": "!!str",
	"config.directory":         "!!str",
	"config.format":            "!!str",
}

var mappingFields = map[string]bool{
	"": true, "transports": true, "transports.http": true, "transports.mcp": true,
	"generators": true, "generators.module": true, "config": true,
}

func checkManifestNode(node *yaml.Node, key string) error {
	if key == "plan" {
		return nil
	} // validated with the shared application schema
	if tag, ok := scalarTags[key]; ok {
		if node.Kind == yaml.ScalarNode && node.Tag == tag {
			return nil
		}
		return fmt.Errorf("unexpected type for %s", key)
	}
	if !mappingFields[key] {
		return fmt.Errorf("unknown field at line %d", node.Line)
	}
	if node.Kind != yaml.MappingNode {
		return fmt.Errorf("expected a mapping at line %d", node.Line)
	}
	seen := make(map[string]bool)
	for index := 0; index < len(node.Content); index += 2 {
		field := node.Content[index]
		if field.Kind != yaml.ScalarNode || field.Tag != "!!str" || field.Value == "" || strings.Contains(field.Value, ".") {
			return fmt.Errorf("invalid field at line %d", field.Line)
		}
		if seen[field.Value] {
			return fmt.Errorf("duplicate field at line %d", field.Line)
		}
		seen[field.Value] = true
		path := field.Value
		if key != "" {
			path = key + "." + path
		}
		if err := checkManifestNode(node.Content[index+1], path); err != nil {
			return err
		}
	}
	if key == "" && (!seen["version"] || !seen["name"] || !seen["language"]) {
		return errors.New("version, name and language are required")
	}
	return nil
}

func (manifest Manifest) validate() error {
	switch {
	case manifest.Version != 1 && manifest.Version != 2:
		return errors.New("version must be 1 or 2")
	case !slug.MatchString(manifest.Name):
		return errors.New("name must be a lowercase slug")
	case manifest.Language != "go" && manifest.Language != "typescript":
		return errors.New("language must be go or typescript")
	case manifest.Generators.Module.Layout != "compact" && manifest.Generators.Module.Layout != "split":
		return errors.New("generators.module.layout must be compact or split")
	case !filepath.IsLocal(manifest.Config.Directory):
		return errors.New("config.directory must be a relative path inside the project")
	case manifest.Config.Format != "yaml":
		return errors.New("config.format must be yaml")
	default:
		return nil
	}
}

func parseManifest(data []byte) (Manifest, error) {
	manifest, _, err := ParseDocument(data)
	return manifest, err
}

// ParseDocument separates the startup profile from the optional generation
// plan. Callers that package the profile never carry the plan into dist/app.
func ParseDocument(data []byte) (Manifest, []byte, error) {
	decoder := yaml.NewDecoder(bytes.NewReader(data))
	var doc yaml.Node
	if err := decoder.Decode(&doc); err != nil || len(doc.Content) != 1 {
		return Manifest{}, nil, errors.New("expected a YAML mapping")
	}
	if err := decoder.Decode(&yaml.Node{}); err != io.EOF {
		return Manifest{}, nil, errors.New("expected a single YAML document")
	}
	if !jsonNode(&doc) {
		return Manifest{}, nil, errors.New("expected plain YAML without anchors or aliases")
	}
	if err := checkManifestNode(doc.Content[0], ""); err != nil {
		return Manifest{}, nil, err
	}
	var header struct{ Name, Language string }
	if err := doc.Decode(&header); err != nil {
		return Manifest{}, nil, errors.New("could not decode project header")
	}
	manifest := Default(header.Name, header.Language)
	if err := doc.Decode(&manifest); err != nil {
		return Manifest{}, nil, errors.New("could not decode project fields")
	}
	if err := manifest.validate(); err != nil {
		return Manifest{}, nil, err
	}
	plan, err := embeddedPlan(doc.Content[0], manifest)
	return manifest, plan, err
}

// Load reads groot.yaml. Only projects without that file use legacy discovery.
func Load(root string) (Manifest, error) {
	path := filepath.Join(root, "groot.yaml")
	data, err := os.ReadFile(path)
	if err == nil {
		manifest, err := parseManifest(data)
		if err != nil {
			return Manifest{}, fmt.Errorf("groot.yaml: %w", err)
		}
		return manifest, nil
	}
	if !errors.Is(err, os.ErrNotExist) {
		return Manifest{}, err
	}
	// A broken symlink is still an explicit manifest.
	if _, err := os.Lstat(path); !errors.Is(err, os.ErrNotExist) {
		return Manifest{}, fmt.Errorf("could not read groot.yaml")
	}
	return inferLegacy(root)
}

func inferLegacy(root string) (Manifest, error) {
	var pkg struct {
		Name  string
		Groot struct{ Language string }
	}
	if data, err := os.ReadFile(filepath.Join(root, "package.json")); err == nil &&
		json.Unmarshal(data, &pkg) == nil && pkg.Groot.Language == "typescript" {
		manifest := Default(pkg.Name, "typescript")
		manifest.Legacy = true
		return manifest, nil
	}
	if _, err := os.Stat(filepath.Join(root, "go.mod")); err != nil {
		return Manifest{}, errors.New("run from a Groot project directory")
	}
	absolute, err := filepath.Abs(root)
	if err != nil {
		return Manifest{}, err
	}
	name, err := stagedLegacyName(absolute)
	if err != nil {
		return Manifest{}, err
	}
	if name == "" {
		name = filepath.Base(absolute)
	}
	manifest := Default(name, "go")
	manifest.Legacy = true
	return manifest, nil
}
