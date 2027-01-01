package project

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/techsavvyash/groot/internal/filetree"
	"gopkg.in/yaml.v3"
)

func TestPlanAndStartupProfile(t *testing.T) {
	for _, language := range []string{"go", "typescript"} {
		t.Run(language, func(t *testing.T) {
			profile := []byte("# deployment settings\nversion: 1\nname: orders\nlanguage: " + language + "\ntransports:\n  http: {enabled: false}\n")
			intent := []byte("version: 1\nmodules:\n  - name: orders\n    services: [{name: preview}]\ngenerate:\n  - {kind: config, target: orders}\n")
			combined, err := WithPlan(profile, intent)
			if err != nil {
				t.Fatal(err)
			}
			settings, plan, err := ParseDocument(combined)
			if err != nil || settings.Version != 2 || settings.Transports.HTTP.Enabled || !strings.Contains(string(combined), "# deployment settings") {
				t.Fatalf("bad manifest %s, %v", combined, err)
			}
			if !bytes.Contains(plan, []byte("language: "+language)) || !bytes.Contains(plan, []byte("name: preview")) || !bytes.Contains(plan, []byte("kind: config")) {
				t.Fatalf("lost plan: %s", plan)
			}
			next, err := WithPlan(combined, plan)
			if err != nil || !bytes.Equal(combined, next) {
				t.Fatalf("unstable combined document %s, %v", next, err)
			}
			deployment, err := yaml.Marshal(settings)
			if err != nil || bytes.Contains(deployment, []byte("plan:")) || bytes.Contains(deployment, []byte("preview")) {
				t.Fatalf("plan leaked into startup profile: %s, %v", deployment, err)
			}
			if _, err := PlanInput(deployment); err == nil {
				t.Fatal("accepted a code-only profile as a plan")
			}
		})
	}
}

func TestRejectInvalidPlans(t *testing.T) {
	const header = "version: 2\nname: orders\nlanguage: typescript\n"
	const config = "generate: [{kind: config, target: shipping}]\n"
	for _, doc := range []string{
		"version: 1\nname: orders\nlanguage: go\nplan:\n  " + config,
		header + "plan: []\n", header + "plan: null\n", header + "plan: {}\n",
		header + "plan:\n  language: go\n  " + config,
		header + "plan:\n  name: second\n  " + config,
		header + "plan:\n  module: example.org/orders\n  " + config,
		header + "plan:\n  template: books\n",
		header + "plan:\n  modules: []\n",
		header + "plan:\n  modules:\n    - name: items\n      services: [{name: lookup, wrong: true}]\n",
		header + "plan:\n  " + config + "  " + config,
		header + "plan:\n  " + config + "---\n{}\n",
		header + "plan:\n  generate: &steps [{kind: config, target: orders}]\n",
		header + "plan:\n  generate: [{kind: config, target: orders}, {kind: config, target: orders}]\n",
	} {
		if _, _, err := ParseDocument([]byte(doc)); err == nil {
			t.Errorf("accepted %q", doc)
		}
	}
}

func TestScaffoldRespectsReviewedConfigLocation(t *testing.T) {
	for _, lang := range []string{"go", "typescript"} {
		t.Run(lang, func(t *testing.T) {
			dir := t.TempDir()
			if err := Scaffold(dir, Default("orders", lang)); err != nil {
				t.Fatal(err)
			}
			original := []byte("# typed defaults\norders: {limit: 12}\n")
			if err := os.WriteFile(filepath.Join(dir, "config/default.yaml"), original, 0600); err != nil {
				t.Fatal(err)
			}
			data := []byte("version: 2\nname: orders\nlanguage: " + lang + "\nconfig: {directory: deployment/settings}\n")
			if _, err := ConfigureScaffold(dir, data); err != nil {
				t.Fatal(err)
			}
			defaults, err := os.ReadFile(filepath.Join(dir, "deployment/settings/default.yaml"))
			if err != nil || !bytes.Equal(defaults, original) {
				t.Fatalf("lost default configuration: %q, %v", defaults, err)
			}
			if _, err := os.Stat(filepath.Join(dir, "config")); !os.IsNotExist(err) {
				t.Fatal("unexpected duplicate config directory")
			}
			for _, file := range []string{".gitignore", "AGENTS.md", "README.md"} {
				data, err := os.ReadFile(filepath.Join(dir, file))
				if err != nil || !bytes.Contains(data, []byte("deployment/settings/local.yaml")) || bytes.Contains(data, []byte("config/local.yaml")) {
					t.Fatalf("stale path in %s", file)
				}
			}
		})
	}
}

func TestPrivateProjectStages(t *testing.T) {
	dir := t.TempDir()
	root, err := os.OpenRoot(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()
	first, err := StageProject(root, ".groot-plan-", nil)
	if err != nil {
		t.Fatal(err)
	}
	second, err := NewStage(dir, "build-")
	if err != nil {
		t.Fatal(err)
	}
	for _, stage := range []*Stage{first, second} {
		if filepath.Dir(stage.Dir) != filepath.Join(dir, TempPath, "staging") {
			t.Fatalf("unexpected staging location %s", stage.Dir)
		}
		if info, err := os.Stat(stage.Dir); err != nil || info.Mode().Perm()&0077 != 0 {
			t.Errorf("stage must be private: %v, %v", info, err)
		}
	}
	first.Close()
	if _, err := os.Stat(second.Dir); err != nil {
		t.Fatal("closing first stage removed active sibling")
	}
	second.Close()
	for _, name := range []string{"go.mod", "package.json"} {
		stage, err := StageProject(root, ".groot-stage-", map[string]filetree.File{name: {Data: []byte("../runtime")}})
		if err != nil {
			t.Fatal(err)
		}
		defer stage.Close()
		if filepath.Dir(stage.Dir) != filepath.Dir(dir) {
			t.Fatalf("checkout-relative dependency changed location: %s", stage.Dir)
		}
	}
	if err := root.RemoveAll(TempPath); err != nil {
		t.Fatal(err)
	}
	if err := root.MkdirAll(".groot", 0700); err != nil {
		t.Fatal(err)
	}
	external := t.TempDir()
	if err := os.Symlink(external, filepath.Join(dir, TempPath)); err != nil {
		t.Fatal(err)
	}
	if _, err := NewStage(dir, "build-"); err == nil {
		t.Fatal("followed symbolic link in scratch directory")
	}
	if files, err := os.ReadDir(external); err != nil || len(files) > 0 {
		t.Fatalf("wrote to link target: %v, %v", files, err)
	}
}

func TestWithPlanMigratesCommentsAndSchemaHint(t *testing.T) {
	const site = "# yaml-language-server: $schema=https://groot.techsavvyash.dev/spec/"
	const profile = "# profile settings\nversion: 1\nname: orders\nlanguage: go\n"
	const intent = site + "application/v1/application.schema.json\n" + `# Declarations for orders
version: 1
application: # Owned by payments
  name: orders # public API
  language: go
  module: example.org/orders # Go package
# Bootstrap
generate: [{kind: config, target: shipping}]
`
	for _, hint := range []string{"", site + "project/v1/project.schema.json\n"} {
		out, err := WithPlan([]byte(hint+profile), []byte(intent))
		if err != nil {
			t.Fatal(err)
		}
		for _, text := range []string{site, "spec/project/v2/project.schema.json", "# profile settings", "# Declarations for orders", "# Owned by payments", "# public API", "# Go package", "# Bootstrap"} {
			if strings.Count(string(out), text) != 1 {
				t.Fatalf("expected %q exactly once in:\n%s", text, out)
			}
		}
	}
	if _, err := WithPlan([]byte(profile), []byte(intent+"---\nunrelated: data\n")); err == nil {
		t.Fatal("discarded trailing YAML document")
	}
}
