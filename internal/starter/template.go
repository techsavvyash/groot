// Package starter materializes a reviewed native example as an editable project.
// The toolkit owns the input manifest. The user owns every copied source file.
package starter

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"

	"github.com/techsavvyash/groot/internal/filetree"
	"github.com/techsavvyash/groot/internal/planning"
	"github.com/techsavvyash/groot/internal/project"
	"gopkg.in/yaml.v3"
)

type Summary struct {
	Name        string   `json:"name"`
	Description string   `json:"description"`
	Languages   []string `json:"languages"`
}

type manifest struct {
	Version     int                 `json:"version"`
	Description string              `json:"description"`
	Files       map[string][]string `json:"files"`
}

var slug = regexp.MustCompile(`^[a-z][a-z0-9]*(-[a-z][a-z0-9]*)*$`)
var migration = regexp.MustCompile(`^migrations/[0-9]{3,}_[a-z0-9][a-z0-9_-]*\.sql$`)

// One manifest lists the reviewed files for all languages. Each language
// has a complete example project, including its own groot.yaml.
const manifestSuffix = ".template.json"

func manifestPath(template string) string {
	return filepath.Join("examples", template+manifestSuffix)
}

func exampleName(template, language string) string {
	if language == "typescript" {
		language = "ts"
	}
	return template + "-" + language
}

func readManifest(root *os.Root, name string) (manifest, error) {
	var m manifest
	if !slug.MatchString(name) || len(name) > 64 {
		return m, errors.New("invalid template name")
	}
	f, err := filetree.Read(root, manifestPath(name))
	if err != nil {
		return m, err
	}
	if !f.Exists() {
		return m, fmt.Errorf("unknown template %q. Run groot templates", name)
	}
	if json.Unmarshal(f.Data, &m) != nil || m.Version != 1 || m.Description == "" || len(m.Files) == 0 {
		return m, fmt.Errorf("invalid template manifest for %s", name)
	}
	for language, files := range m.Files {
		if language != "go" && language != "typescript" {
			return m, fmt.Errorf("invalid language in %s template", name)
		}
		if !slices.Contains(files, "groot.yaml") && !slices.Contains(files, "application.yaml") {
			return m, fmt.Errorf("missing groot.yaml in %s template for %s", name, language)
		}
		for _, path := range files {
			if !validSource(language, path) {
				return m, fmt.Errorf("invalid source path in %s template: %q", name, path)
			}
		}
	}
	return m, nil
}

// List discovers only templates shipped by the selected toolkit.
func List(framework string) ([]Summary, error) {
	root, err := os.OpenRoot(framework)
	if err != nil {
		return nil, err
	}
	defer root.Close()
	result := []Summary{}
	entries, err := fs.ReadDir(root.FS(), "examples")
	if errors.Is(err, os.ErrNotExist) {
		return result, nil
	}
	if err != nil {
		return nil, err
	}
	for _, entry := range entries {
		name, ok := strings.CutSuffix(entry.Name(), manifestSuffix)
		if !ok || !slug.MatchString(name) {
			continue
		}
		m, err := readManifest(root, name)
		if err != nil {
			return nil, err
		}
		item := Summary{Name: name, Description: m.Description}
		for language := range m.Files {
			item.Languages = append(item.Languages, language)
		}
		slices.Sort(item.Languages)
		result = append(result, item)
	}
	return result, nil
}

func validSource(language, path string) bool {
	if !fs.ValidPath(path) || strings.ContainsAny(path, "\\:\x00") {
		return false
	}
	switch path {
	case "README.md", "AGENTS.md", ".gitignore", "groot.yaml", "application.yaml", "config/default.yaml":
		return true
	}
	if path == project.StatePath {
		return language == "typescript"
	}
	if migration.MatchString(path) {
		return true
	}
	if strings.HasSuffix(path, "/groot.model.yaml") {
		base := map[string]string{"go": "internal/", "typescript": "src/modules/"}[language]
		return base != "" && strings.HasPrefix(path, base) && slug.MatchString(strings.TrimSuffix(strings.TrimPrefix(path, base), "/groot.model.yaml"))
	}
	top, _, _ := strings.Cut(path, "/")
	for _, part := range strings.Split(path, "/") {
		if part == ".git" || part == "node_modules" || part == ".groot" || part == "dist" {
			return false
		}
	}
	ext := filepath.Ext(path)
	if language == "go" {
		return path == "go.mod" || path == "go.sum" || ((top == "internal" || top == "cmd") && (ext == ".go" || ext == ".sql"))
	}
	switch path {
	case "package.json", "package-lock.json", "tsconfig.json", ".groot.json", ".groot-generated.json", ".groot-port-bindings.json", ".groot-families.json", ".groot-errors.json":
		return true
	}
	return (top == "src" || top == "test") && (ext == ".ts" || ext == ".mjs" || ext == ".sql")
}

// Create copies exactly the source allowlist into a new directory. Runtime
// bundles, dependency installations, credentials, APIs and outputs are never
// copied from the example. The caller stages the directory before publishing.
func Create(framework, template, dir string, app planning.Application) error {
	if err := app.Validate(); err != nil {
		return err
	}
	root, err := os.OpenRoot(framework)
	if err != nil {
		return err
	}
	defer root.Close()
	meta, err := readManifest(root, template)
	if err != nil {
		return err
	}
	if len(meta.Files[app.Language]) == 0 {
		return fmt.Errorf("template %s does not support %s", template, app.Language)
	}
	example := exampleName(template, app.Language)
	source := filepath.Join("examples", example)
	files := make(map[string][]byte)
	for _, name := range meta.Files[app.Language] {
		file, err := filetree.Read(root, filepath.Join(source, filepath.FromSlash(name)))
		if err != nil {
			return err
		}
		if _, duplicate := files[name]; duplicate || !file.Exists() {
			return fmt.Errorf("missing or duplicate template source %s", name)
		}
		files[name] = file.Data
	}
	sourcePlan := files["groot.yaml"]
	if sourcePlan == nil {
		sourcePlan = files["application.yaml"]
	}
	spec, err := planning.ParseApplication(sourcePlan)
	if err != nil || spec.Application == nil || spec.Application.Name != example ||
		spec.Application.Language != app.Language || spec.Application.Template != template {
		return fmt.Errorf("invalid source application for template %s in %s", template, source)
	}
	switch app.Language {
	case "go":
		if app.Module == "" {
			app.Module = "example.com/" + app.Name
		}
		if err := renameGo(files, example, app); err != nil {
			return err
		}
	case "typescript":
		if err := renameTypeScript(files, example, app.Name); err != nil {
			return err
		}
	}
	for _, name := range []string{"README.md", "AGENTS.md"} {
		if data, ok := files[name]; ok {
			first, rest, _ := bytes.Cut(data, []byte("\n"))
			if bytes.Equal(first, []byte("# "+example)) || bytes.Equal(first, []byte("# "+example+" agent guide")) {
				files[name] = append(append(bytes.Replace(first, []byte("# "+example), []byte("# "+app.Name), 1), '\n'), rest...)
			}
		}
	}
	intent, err := planning.WithTarget(sourcePlan, app)
	if err != nil {
		return err
	}
	profile := files["groot.yaml"]
	if profile == nil {
		profile, err = yaml.Marshal(project.Default(app.Name, app.Language))
		if err != nil {
			return err
		}
	}
	delete(files, "application.yaml")
	files["groot.yaml"], err = project.WithPlan(profile, intent)
	if err != nil {
		return err
	}
	if err = os.Mkdir(dir, 0755); err != nil {
		return err
	}
	dest, err := os.OpenRoot(dir)
	if err != nil {
		return err
	}
	defer dest.Close()
	for path, data := range files {
		name := filepath.FromSlash(path)
		if err := dest.MkdirAll(filepath.Dir(name), 0755); err != nil {
			return err
		}
		if err := dest.WriteFile(name, data, 0644); err != nil {
			return err
		}
	}
	return project.Scaffold(dir, project.Default(app.Name, app.Language))
}
