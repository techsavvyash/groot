package project

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestLoadManifestDefaultsAndOverrides(t *testing.T) {
	for _, language := range []string{"go", "typescript"} {
		t.Run(language, func(t *testing.T) {
			root := t.TempDir()
			data := "version: 1\nname: shipping\nlanguage: " + language + "\ntransports:\n  http:\n    enabled: false\nconfig:\n  directory: deployment/settings\n"
			if err := os.WriteFile(filepath.Join(root, "groot.yaml"), []byte(data), 0644); err != nil {
				t.Fatal(err)
			}
			manifest, err := Load(root)
			want := Default("shipping", language)
			want.Version = 1
			want.Transports.HTTP.Enabled = false
			want.Config.Directory = "deployment/settings"
			if err != nil || manifest != want {
				t.Fatalf("got %+v, %v, want %+v", manifest, err, want)
			}
		})
	}
}

func TestManifestRejectsInvalidExplicitSettings(t *testing.T) {
	for label, yaml := range map[string]string{
		"empty":          "",
		"missing name":   "version: 1\nlanguage: go\n",
		"unknown":        "version: 1\nname: shipping\nlanguage: go\nconfig:\n  file: default.yaml\n",
		"duplicate":      "version: 1\nname: shipping\nname: checkout\nlanguage: go\n",
		"second doc":     "version: 1\nname: shipping\nlanguage: go\n---\n{}\n",
		"wrong version":  "version: 3\nname: shipping\nlanguage: go\n",
		"quoted version": "version: '1'\nname: shipping\nlanguage: go\n",
		"numeric name":   "version: 1\nname: 12\nlanguage: go\n",
		"layout":         "version: 1\nname: shipping\nlanguage: go\ngenerators:\n  module:\n    layout: flat\n",
		"transport":      "version: 1\nname: shipping\nlanguage: go\ntransports:\n  http:\n    enabled: 'false'\n",
		"outside root":   "version: 1\nname: shipping\nlanguage: go\nconfig:\n  directory: ../other\n",
	} {
		t.Run(label, func(t *testing.T) {
			root := t.TempDir()
			// Legacy discovery must succeed in the absence of the manifest.
			if err := os.WriteFile(filepath.Join(root, "package.json"), []byte(`{"name":"shipping","groot":{"language":"typescript"}}`), 0644); err != nil {
				t.Fatal(err)
			}
			legacy, err := Load(root)
			if err != nil || !legacy.Legacy || legacy.Language != "typescript" {
				t.Fatalf("legacy discovery: %+v, %v", legacy, err)
			}
			if err := os.WriteFile(filepath.Join(root, "groot.yaml"), []byte(yaml), 0644); err != nil {
				t.Fatal(err)
			}
			if _, err := Load(root); err == nil || !strings.Contains(err.Error(), "groot.yaml") {
				t.Fatalf("expected explicit manifest error, got %v", err)
			}
		})
	}
}

func TestScaffoldProjectFiles(t *testing.T) {
	root := t.TempDir()
	want := Default("shipping", "go")
	want.Config.Directory = "deployment"
	if err := Scaffold(root, want); err != nil {
		t.Fatal(err)
	}
	got, err := Load(root)
	if got != want || err != nil {
		t.Fatalf("scaffold manifest: %+v, %v", got, err)
	}
	for name, text := range map[string]string{
		"AGENTS.md":               "groot config sync",
		".env.example":            "#",
		"deployment/default.yaml": "{}",
		".gitignore":              "/deployment/local.yaml\n",
	} {
		data, err := os.ReadFile(filepath.Join(root, name))
		if !strings.Contains(string(data), text) || err != nil {
			t.Fatalf("%s = %q, %v", name, data, err)
		}
	}
}

func TestScaffoldGuidesForBothLanguages(t *testing.T) {
	for _, language := range []string{"go", "typescript"} {
		t.Run(language, func(t *testing.T) {
			root := t.TempDir()
			manifest := Default("example", language)
			manifest.Config.Directory = "deployment/settings"
			if err := Scaffold(root, manifest); err != nil {
				t.Fatal(err)
			}
			read := func(name string) string {
				t.Helper()
				data, err := os.ReadFile(filepath.Join(root, name))
				if err != nil {
					t.Fatal(err)
				}
				return string(data)
			}
			guide, readme := read("AGENTS.md"), read("README.md")
			for _, want := range []string{"groot wire", "groot check", "groot test", "groot build", "groot doctor", "groot config sync", "deployment/settings/local.yaml", "OpenTelemetry", "--dry-run"} {
				if !strings.Contains(guide, want) {
					t.Errorf("agent guide missing %q", want)
				}
			}
			for _, want := range []string{"groot generate module tracking", "groot generate service tracking/lookup", "groot openapi --json", "groot mcp tools --json", "deployment/settings/default.yaml", "deployment/settings/local.yaml", "https://groot.techsavvyash.dev/quickstart", "AGENTS.md", ".groot/runtime"} {
				if !strings.Contains(readme, want) {
					t.Errorf("README missing %q", want)
				}
			}
			if language == "typescript" {
				for _, want := range []string{"src/modules/<module>", "@groot", "Effect.run*", "Context", "Layers"} {
					if !strings.Contains(guide, want) {
						t.Errorf("TypeScript guide missing %q", want)
					}
				}
				if !strings.Contains(readme, "npm ci") {
					t.Error("missing TypeScript install command")
				}
			} else if !strings.Contains(guide, "internal/<module>") || !strings.Contains(readme, "go mod download") {
				t.Error("missing Go paths or install command")
			}
			if strings.Contains(guide, "{{") || strings.Contains(readme, "{{") {
				t.Error("unexpanded template token")
			}
		})
	}
}

func TestScaffoldPreservesExistingProjectFiles(t *testing.T) {
	root := t.TempDir()
	manifest := Default("example", "go")
	manifest.Config.Directory = "deployment"
	if err := os.MkdirAll(filepath.Join(root, "deployment"), 0755); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"README.md", "AGENTS.md", "groot.yaml", ".env.example", "deployment/default.yaml"} {
		if err := os.WriteFile(filepath.Join(root, name), []byte("handwritten\n"), 0644); err != nil {
			t.Fatal(err)
		}
	}
	if err := Scaffold(root, manifest); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"README.md", "AGENTS.md", "groot.yaml", ".env.example", "deployment/default.yaml"} {
		data, err := os.ReadFile(filepath.Join(root, name))
		if err != nil || string(data) != "handwritten\n" {
			t.Fatalf("%s changed: %q %v", name, data, err)
		}
	}
}
