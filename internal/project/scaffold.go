package project

import (
	_ "embed"
	"errors"
	"os"
	"path/filepath"
	"strings"

	"gopkg.in/yaml.v3"
)

// Scaffold adds the project manifest and configuration workflow to a freshly created service.
func Scaffold(root string, manifest Manifest) error {
	if err := manifest.validate(); err != nil {
		return err
	}
	data, err := yaml.Marshal(manifest)
	if err != nil {
		return err
	}
	configDir := filepath.Join(root, manifest.Config.Directory)
	if err := os.MkdirAll(configDir, 0755); err != nil {
		return err
	}
	files := []struct {
		name string
		data string
	}{
		{filepath.Join(root, "groot.yaml"), string(data)},
		{filepath.Join(root, "AGENTS.md"), instructions(manifest)},
		{filepath.Join(root, "README.md"), readme(manifest)},
		{filepath.Join(configDir, "default.yaml"), "# Shared non-secret configuration defaults.\n{}\n"},
		{filepath.Join(root, ".env.example"), "# Copy key names into your deployment environment and supply values there.\n"},
	}
	for _, file := range files {
		output, err := os.OpenFile(file.name, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0644)
		if errors.Is(err, os.ErrExist) {
			continue
		}
		if err != nil {
			return err
		}
		_, writeErr := output.WriteString(file.data)
		closeErr := output.Close()
		if writeErr != nil {
			return writeErr
		}
		if closeErr != nil {
			return closeErr
		}
	}
	return addIgnorePatterns(root, manifest)
}

//go:embed guide_agents.md.tmpl
var agentsTemplate string

//go:embed guide_readme.md.tmpl
var readmeTemplate string

func instructions(manifest Manifest) string {
	location, test := "`internal/<module>`", "`go test ./...`"
	language := "- Keep domain, application and ports independent of Groot, transport, storage drivers and OpenTelemetry. Put I/O in adapters.\n- Declare providers and bindings in the module and bootstrap packages. Pass context through operations and release acquired resources.\n"
	if manifest.Language == "typescript" {
		location, test = "`src/modules/<module>`", "`npm test`"
		language = "- Keep domain, application and ports independent of `@groot`, Node I/O, transport, storage drivers and OpenTelemetry. Put I/O in adapters.\n- Return Effects from application services. Avoid `Effect.run*`, unmanaged promises and async I/O in core. Use Context service tags and scoped Layers at composition, and release resources through Effect scope.\n- Edit native module and bootstrap declarations. Leave `src/bootstrap/composition.generated.ts` generated.\n"
	}
	return strings.NewReplacer("{{NAME}}", manifest.Name, "{{LOCATION}}", location, "{{LANGUAGE}}", language, "{{LOCAL}}", "`"+filepath.ToSlash(filepath.Join(manifest.Config.Directory, "local.yaml"))+"`", "{{TEST}}", test).Replace(agentsTemplate)
}

func readme(manifest Manifest) string {
	install, location, source := "`go mod download`", "`internal/<module>`", "Go packages"
	if manifest.Language == "typescript" {
		install, location, source = "`npm ci`", "`src/modules/<module>`", "TypeScript modules"
	}
	return strings.NewReplacer("{{NAME}}", manifest.Name, "{{SOURCE}}", source, "{{INSTALL}}", install, "{{LOCATION}}", location, "{{DEFAULT}}", "`"+filepath.ToSlash(filepath.Join(manifest.Config.Directory, "default.yaml"))+"`", "{{LOCAL}}", "`"+filepath.ToSlash(filepath.Join(manifest.Config.Directory, "local.yaml"))+"`").Replace(readmeTemplate)
}

func addIgnorePatterns(root string, manifest Manifest) error {
	path := filepath.Join(root, ".gitignore")
	data, err := os.ReadFile(path)
	if err != nil && !os.IsNotExist(err) {
		return err
	}
	return os.WriteFile(path, IgnorePatterns(data, manifest), 0644)
}

// IgnorePatterns upgrades only the old Groot entries, keeping user rules.
func IgnorePatterns(data []byte, manifest Manifest) []byte {
	patterns := []string{".env", "/" + filepath.ToSlash(filepath.Join(manifest.Config.Directory, "local.yaml")), "/dist/", "/.groot/tmp/"}
	if manifest.Language == "typescript" {
		patterns = append(patterns, "!/.groot/runtime/typescript/dist/", "!/.groot/runtime/typescript/dist/**")
	}
	if manifest.Language == "go" {
		patterns = append(patterns, "/service")
	}
	newline := "\n"
	if strings.Contains(string(data), "\r\n") {
		newline = "\r\n"
	}
	var existing []string
	for _, line := range strings.Split(strings.TrimRight(strings.ReplaceAll(string(data), "\r\n", "\n"), "\n"), "\n") {
		if line == "/.groot/*" || line == "!/.groot/runtime/" || (manifest.Language == "go" && (line == "!/.groot/runtime/typescript/dist/" || line == "!/.groot/runtime/typescript/dist/**")) {
			continue
		}
		existing = append(existing, line)
	}
	contents := strings.Join(existing, newline)
	for _, pattern := range patterns {
		found := false
		for _, line := range existing {
			if strings.TrimPrefix(line, "/") == strings.TrimPrefix(pattern, "/") {
				found = true
				break
			}
		}
		if !found {
			if contents != "" {
				contents += newline
			}
			contents += pattern
		}
	}
	return []byte(contents + newline)
}
