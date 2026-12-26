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
		"wrong version":  "version: 2\nname: shipping\nlanguage: go\n",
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
