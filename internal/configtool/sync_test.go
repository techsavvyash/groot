package configtool

import (
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/techsavvyash/groot/runtimes/go/config"
)

func TestSyncPreservesEditsAndReportsObsoleteKeys(t *testing.T) {
	root := t.TempDir()
	dir := filepath.Join(root, "deployment")
	if err := os.Mkdir(dir, 0755); err != nil {
		t.Fatal(err)
	}
	defaultPath := filepath.Join(dir, "default.yaml")
	localPath := filepath.Join(dir, "local.yaml")
	envPath := filepath.Join(root, ".env.example")
	local := "# ignored local settings\napp:\n  title: private-test-data\n"
	env := "# Existing example\nexport GROOT_APP__TITLE=example"
	writeTestFile(t, localPath, local)
	writeTestFile(t, envPath, env)
	writeTestFile(t, defaultPath, `# user header
app:
  old_title: "operator choice" # user value
  obsolete: 10
  other_old: true
# user footer
`)
	writeTestFile(t, filepath.Join(dir, "production.yaml"), "app.retired: 9\n")
	definitions := []config.Definition{
		{Key: "app.title", Type: "string", Lifecycle: "startup", Default: "starter", Aliases: []string{"app.old_title"}},
		{Key: "app.enabled", Type: "bool", Lifecycle: "startup", Default: false},
		{Key: "app.exact", Type: "int64", Lifecycle: "startup", Default: json.Number("9223372036854775807")},
		{Key: "app.token", Type: "string", Lifecycle: "startup", Sensitive: true},
	}
	result, err := Sync(root, "deployment", definitions)
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(result.Added, []string{"app.enabled", "app.exact"}) {
		t.Fatalf("added %v", result.Added)
	}
	want := []Obsolete{{"default.yaml", "app.obsolete"}, {"default.yaml", "app.other_old"}, {"production.yaml", "app.retired"}}
	if !reflect.DeepEqual(want, result.Obsolete) {
		t.Fatalf("obsolete = %v, want %v", result.Obsolete, want)
	}
	first := readTestFile(t, defaultPath)
	for _, text := range []string{"# user header", "# user value", "# user footer", `"operator choice"`, "enabled: false", "exact: 9223372036854775807"} {
		if !strings.Contains(first, text) {
			t.Fatalf("missing %q in YAML:\n%s", text, first)
		}
	}
	if strings.Contains(first, "token:") || strings.Contains(first, "  title:") {
		t.Fatalf("added sensitive key or canonical alias to YAML:\n%s", first)
	}
	schemaPath := filepath.Join(dir, "schema.json")
	schema := readTestFile(t, schemaPath)
	nextEnv := readTestFile(t, envPath)
	if !strings.Contains(nextEnv, env+"\n") || !strings.Contains(nextEnv, "GROOT_APP__TOKEN=\n") ||
		strings.Count(nextEnv, "GROOT_APP__TITLE") != 1 {
		t.Fatalf("env example changed unexpectedly:\n%s", nextEnv)
	}
	if readTestFile(t, localPath) != local {
		t.Fatal("sync changed the local override")
	}
	result, err = Sync(root, "deployment", definitions)
	if err != nil || len(result.Added) != 0 || !reflect.DeepEqual(want, result.Obsolete) {
		t.Fatalf("second sync: %+v, %v", result, err)
	}
	for path, want := range map[string]string{defaultPath: first, schemaPath: schema, envPath: nextEnv} {
		if got := readTestFile(t, path); got != want {
			t.Fatalf("unstable output in %s", path)
		}
	}
}

func TestSyncKeepsCommentOnlyOverlay(t *testing.T) {
	root := t.TempDir()
	dir := filepath.Join(root, "config")
	if err := os.Mkdir(dir, 0755); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, "default.yaml")
	writeTestFile(t, path, "# keep me\n")
	if _, err := Sync(root, "config", []config.Definition{{Key: "feature.enabled", Type: "bool", Default: false, Lifecycle: "startup"}}); err != nil {
		t.Fatal(err)
	}
	if data := readTestFile(t, path); !strings.Contains(data, "# keep me") {
		t.Fatalf("lost comment in %s", data)
	}
}

func TestSyncKeepsMalformedYAMLValueOutOfDiagnostics(t *testing.T) {
	root := t.TempDir()
	dir := filepath.Join(root, "config")
	if err := os.Mkdir(dir, 0755); err != nil {
		t.Fatal(err)
	}
	const private = "opaque-test-secret"
	data := "feature:\n  token: [" + private
	path := filepath.Join(dir, "default.yaml")
	writeTestFile(t, path, data)
	if _, err := Sync(root, "config", nil); err == nil || strings.Contains(err.Error(), private) {
		t.Fatalf("unsafe or absent diagnostic: %v", err)
	}
	if got := readTestFile(t, path); got != data {
		t.Fatalf("mutated invalid YAML: %s", got)
	}
}

func writeTestFile(t *testing.T, path, data string) {
	t.Helper()
	if err := os.WriteFile(path, []byte(data), 0644); err != nil {
		t.Fatal(err)
	}
}

func readTestFile(t *testing.T, path string) string {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

func TestSyncRejectsSymlinkAncestorsAndTargets(t *testing.T) {
	outside := t.TempDir()
	for _, kind := range []string{"ancestor", "target", "read-input"} {
		t.Run(kind, func(t *testing.T) {
			root := t.TempDir()
			dir := filepath.Join(root, "config")
			destination := filepath.Join(outside, "unwritten")
			if kind == "ancestor" {
				if err := os.Symlink(outside, dir); err != nil {
					t.Fatal(err)
				}
			} else {
				if err := os.Mkdir(dir, 0755); err != nil {
					t.Fatal(err)
				}
				writeTestFile(t, filepath.Join(dir, "default.yaml"), "# original\n")
				name := "schema.json"
				if kind == "read-input" {
					name = "production.yaml"
				}
				if err := os.Symlink(destination, filepath.Join(dir, name)); err != nil {
					t.Fatal(err)
				}
			}
			defs := []config.Definition{{Key: "service.enabled", Type: "bool", Default: true, Lifecycle: "startup"}}
			if _, err := Sync(root, "config", defs); err == nil {
				t.Fatal("sync accepted a symlink")
			}
			if _, err := os.Stat(destination); !os.IsNotExist(err) {
				t.Fatalf("sync wrote outside the project: %v", err)
			}
			if kind != "ancestor" && readTestFile(t, filepath.Join(dir, "default.yaml")) != "# original\n" {
				t.Fatal("sync modified the defaults before detecting the conflict")
			}
			if _, err := os.Stat(filepath.Join(root, ".env.example")); !os.IsNotExist(err) {
				t.Fatalf("sync wrote an env example: %v", err)
			}
		})
	}
}
