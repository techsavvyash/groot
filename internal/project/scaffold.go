package project

import (
	"fmt"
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
		{filepath.Join(configDir, "default.yaml"), "# Shared non-secret configuration defaults.\n{}\n"},
		{filepath.Join(root, ".env.example"), "# Copy key names into your deployment environment and supply values there.\n"},
	}
	for _, file := range files {
		if err := os.WriteFile(file.name, []byte(file.data), 0644); err != nil {
			return err
		}
	}
	return addIgnorePatterns(root, manifest)
}

func instructions(manifest Manifest) string {
	layer, test := "`internal/<module>`", "`go test ./...`"
	wiring := "- Run `groot wire` after changing the provider graph.\n"
	if manifest.Language == "typescript" {
		layer, test = "`src/modules/<module>`", "`npm test`"
		wiring = ""
	}
	lines := []string{
		"# %s\n\n",
		"- Run Groot commands from this directory. `groot.yaml` holds project settings.\n",
		"- Put business logic and ports in %s. Keep transport bindings and outbound adapters separate.\n",
		"- Declare typed configuration in the module. Run `groot config sync` to update `%s/default.yaml`, `%s/schema.json` and `.env.example`.\n",
		"- Supply credentials through environment variables. Keep local overrides in `%s/local.yaml`.\n",
		"- Run `groot check` and %s before submitting changes.\n",
		"%s",
	}
	return fmt.Sprintf(strings.Join(lines, ""), manifest.Name, layer, manifest.Config.Directory,
		manifest.Config.Directory, manifest.Config.Directory, test, wiring)
}

func addIgnorePatterns(root string, manifest Manifest) error {
	path := filepath.Join(root, ".gitignore")
	data, err := os.ReadFile(path)
	if err != nil && !os.IsNotExist(err) {
		return err
	}
	patterns := []string{
		".env", "/" + filepath.ToSlash(filepath.Join(manifest.Config.Directory, "local.yaml")),
		"/dist/", "/.groot/*", "!/.groot/runtime/", "!/.groot/runtime/typescript/dist/", "!/.groot/runtime/typescript/dist/**",
	}
	if manifest.Language == "go" {
		patterns = append(patterns, "/service")
	}
	contents := strings.TrimRight(string(data), "\n")
	existing := strings.Split(contents, "\n")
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
				contents += "\n"
			}
			contents += pattern
		}
	}
	return os.WriteFile(path, []byte(contents+"\n"), 0644)
}
