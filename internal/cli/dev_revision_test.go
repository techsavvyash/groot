package cli

import (
	"encoding/json"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/techsavvyash/groot/internal/fullmodel"
	"github.com/techsavvyash/groot/internal/project"
)

func TestDevCandidateChecksTrackedContractsBeforeBuilding(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("requires a shell subprocess")
	}
	parent := t.TempDir()
	source := filepath.Join(parent, "books")
	writeDevFixture(t, source, "api/openapi.json", "reviewed API")
	writeDevFixture(t, source, "api/mcp.json", "reviewed tools")
	writeDevFixture(t, source, "api/local.yaml", "deployment settings")
	writeDevFixture(t, source, "src/index.ts", "source")
	writeDevFixture(t, source, "deployment/overrides/local.yml", "override settings")
	writeDevFixture(t, source, "deployment/public.ts", "sibling source")
	trace := filepath.Join(parent, "trace")
	t.Setenv("GROOT_TEST_DEV_TRACE", trace)
	t.Setenv("GROOT_CONFIG_DIRECTORY", "deployment/overrides")

	cli := filepath.Join(parent, "groot")
	script := `#!/bin/sh
set -eu
printf '%s:%s\n' "$1" "$PWD" >> "$GROOT_TEST_DEV_TRACE"
case "$1" in
	wire) exit 0 ;;
	check)
		[ -f api/openapi.json ] && [ -f api/mcp.json ] || exit 3
		[ ! -e api/local.yaml ] && [ ! -e deployment/overrides ] || exit 5
		[ -f deployment/public.ts ] || exit 6
		echo 'api/openapi.json is missing or stale; run groot contracts export' >&2
		exit 1 ;;
	*) exit 4 ;;
esac
`
	if err := os.WriteFile(cli, []byte(script), 0755); err != nil {
		t.Fatal(err)
	}
	manifest := project.Default("books", "typescript")
	manifest.Config.Directory = "api"
	mockDevWire(t, parent, cli)
	revision, err := prepareRevision(t.Context(), source, cli, manifest, launchOptions{})
	if revision != nil || err == nil || !strings.Contains(err.Error(), "api/openapi.json is missing or stale") {
		t.Fatalf("tracked-contract gate did not reject the revision: %v", err)
	}
	calls, err := os.ReadFile(trace)
	if err != nil {
		t.Fatal(err)
	}
	lines := strings.Split(strings.TrimSpace(string(calls)), "\n")
	if len(lines) != 2 {
		t.Fatalf("unexpected dev subprocesses: %s", calls)
	}
	wirePath := strings.TrimPrefix(lines[0], "wire:")
	if wirePath == lines[0] || lines[1] != "check:"+wirePath || !strings.HasPrefix(filepath.Base(wirePath), ".groot-stage-") {
		t.Fatalf("validation did not use one private candidate: %s", calls)
	}
	if _, err := os.Stat(wirePath); !os.IsNotExist(err) {
		t.Fatalf("failed revision left its staging path: %v", err)
	}
	if contents, err := os.ReadFile(filepath.Join(source, "api/openapi.json")); err != nil || string(contents) != "reviewed API" {
		t.Fatalf("failed revision changed the tracked contract: %q (%v)", contents, err)
	}
}

func TestDevFingerprintTracksContractFilesInSettingsDirectory(t *testing.T) {
	root := t.TempDir()
	writeDevFixture(t, root, "api/openapi.json", "reviewed API")
	before, err := devFingerprint(root, "api")
	if err != nil {
		t.Fatal(err)
	}
	writeDevFixture(t, root, "api/local.yaml", "new credentials")
	unchanged, err := devFingerprint(root, "api")
	if err != nil || unchanged != before {
		t.Fatalf("changing settings affected the candidate fingerprint: %v", err)
	}
	writeDevFixture(t, root, "api/openapi.json", "a new API")
	changed, err := devFingerprint(root, "api")
	if err != nil || changed == before {
		t.Fatalf("changing the tracked contract failed to affect the fingerprint: %v", err)
	}
}

func TestDevSettingsOverridePreservesMixedSourceDirectories(t *testing.T) {
	for _, tc := range []struct {
		name, language, override, source, authored string
	}{
		{"root", "go", ".", "cmd/service/main.go", "internal/invoices/groot.model.yaml"},
		{"runtime parent", "go", ".groot", ".groot/runtime/go/go.mod", "internal/invoices/groot.model.yaml"},
		{"nested module", "typescript", "src/modules/invoices", "src/modules/invoices/module.ts", "src/modules/invoices/groot.model.yaml"},
		{"TypeScript root", "typescript", "src", "src/index.ts", "src/modules/invoices/groot.model.yaml"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv("GROOT_ENV", "testing")
			parent := t.TempDir()
			projectDir := filepath.Join(parent, "service")
			override := tc.override
			if tc.name == "nested module" {
				override = filepath.Join(projectDir, override)
			}
			t.Setenv("GROOT_CONFIG_DIRECTORY", override)
			public := []string{project.StatePath, "groot.yaml", "application.yaml", "api/openapi.json", "api/mcp.json", tc.source, tc.authored}
			for _, path := range public {
				writeDevFixture(t, projectDir, path, "source")
			}
			writeDevFixture(t, projectDir, "groot.yaml", "version: 1\nname: books\nlanguage: "+tc.language+"\n")
			private := []string{"config/local.yaml", "config/notes.txt"}
			for _, name := range []string{"default.yaml", "local.yml", "testing.yaml"} {
				private = append(private, filepath.Join(tc.override, name))
			}
			for _, path := range private {
				writeDevFixture(t, projectDir, path, "deployment only")
			}
			root, err := os.OpenRoot(projectDir)
			if err != nil {
				t.Fatal(err)
			}
			defer root.Close()
			settings, err := devSettings(root, "config", tc.language)
			if err != nil {
				t.Fatal(err)
			}
			workspace, files, err := stageProject(root, ".", settings.exclude)
			if err != nil {
				t.Fatal(err)
			}
			defer workspace.Close()
			for _, path := range public {
				if !files[path].Exists() {
					t.Fatalf("settings exclusion lost source file %s", path)
				}
			}
			for _, path := range private {
				if files[path].Exists() {
					t.Fatalf("settings file %s was read into the staging inventory", path)
				}
			}
			before, err := devFingerprint(projectDir, "config")
			if err != nil {
				t.Fatal(err)
			}
			for _, path := range private {
				writeDevFixture(t, projectDir, path, "changed deployment settings")
			}
			unchanged, err := devFingerprint(projectDir, "config")
			if err != nil || before != unchanged {
				t.Fatalf("settings changed the build fingerprint: %v", err)
			}
			writeDevFixture(t, projectDir, tc.source, "changed native source")
			changed, err := devFingerprint(projectDir, "config")
			if err != nil || before == changed {
				t.Fatalf("editing source did not change the build fingerprint: %v", err)
			}
		})
	}
}

func TestDevCandidateVerifiesGoBundleBeforeNativeWiring(t *testing.T) {
	source := filepath.Join(t.TempDir(), "books")
	writeDevFixture(t, source, "go.mod", "module example.com/books\n\ngo 1.25.0\n\nreplace github.com/techsavvyash/groot/runtimes/go => ./.groot/runtime/go\n")
	revision, err := prepareRevision(t.Context(), source, "unused", project.Default("books", "go"), launchOptions{})
	if revision != nil || err == nil || !strings.Contains(err.Error(), "pinned Groot runtime manifest is missing") {
		t.Fatalf("candidate reached native wiring without a verified bundle: %v", err)
	}
}

func TestDevCandidateChecksRequestedHostBeforeCompiling(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("requires a shell subprocess")
	}
	parent := t.TempDir()
	source := filepath.Join(parent, "books")
	writeDevFixture(t, source, "src/index.ts", "source")
	cli := filepath.Join(parent, "groot")
	if err := os.WriteFile(cli, []byte(`#!/bin/sh
case "$1" in
	wire|check) exit 0 ;;
	inspect) cat "$GROOT_TEST_DEV_PROJECTION" ;;
	*) exit 9 ;;
esac
`), 0755); err != nil {
		t.Fatal(err)
	}
	mockDevWire(t, parent, cli)
	t.Setenv("GROOT_TEST_DEV_PROJECTION", filepath.Join(parent, "projection.json"))
	manifest := project.Default("books", "typescript")
	model, err := fullmodel.Build(source, manifest.Name, manifest.Language, map[string]any{
		"hosts": []any{map[string]any{"id": "host:http", "transport": "http", "enabled": true}},
	}, nil)
	if err != nil {
		t.Fatal(err)
	}
	valid, err := json.Marshal(model)
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct{ projection, want string }{
		{string(valid), "requested transport is missing"},
		{strings.Replace(string(valid), `"name":"books"`, `"name":"other"`, 1), "conflicting name"},
		{string(valid) + " {}", "invalid candidate operation projection"},
		{`{"hosts":[{"transport":"http"}]}`, "invalid candidate operation projection"},
	} {
		writeDevFixture(t, parent, "projection.json", tc.projection)
		revision, err := prepareRevision(t.Context(), source, cli, manifest, launchOptions{selected: true, mcp: true})
		if revision != nil || err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Fatalf("want %q before compilation, got %v", tc.want, err)
		}
	}
}

// Route only the private native wire command to the test CLI's wire fixture.
func mockDevWire(t *testing.T, parent, cli string) {
	t.Helper()
	framework := filepath.Join(parent, "framework")
	writeDevFixture(t, framework, "backends/typescript/src/scaffold.ts", "")
	t.Setenv("GROOT_FRAMEWORK", framework)
	t.Setenv("GROOT_TEST_WIRE_CLI", cli)
	t.Setenv("PATH", parent+string(os.PathListSeparator)+os.Getenv("PATH"))
	if err := os.WriteFile(filepath.Join(parent, "node"), []byte(`#!/bin/sh
set -eu
[ "$1" = "$GROOT_FRAMEWORK/backends/typescript/src/scaffold.ts" ]
[ "$2" = "wire" ]
exec "$GROOT_TEST_WIRE_CLI" wire
`), 0755); err != nil {
		t.Fatal(err)
	}
}

func TestPrivateDevWireRefusesUnexpectedSourceEdits(t *testing.T) {
	stage, framework := t.TempDir(), t.TempDir()
	writeDevFixture(t, framework, "backends/typescript/src/scaffold.ts", "")
	t.Setenv("GROOT_FRAMEWORK", framework)
	writeDevFixture(t, stage, "src/modules/books/domain/price.ts", "model")
	err := checkTypeScriptDevCandidate(stage, "groot", func(string, ...string) error {
		writeDevFixture(t, stage, "src/modules/books/domain/price.ts", "changed")
		return nil
	})
	if err == nil || !strings.Contains(err.Error(), "modified project source") {
		t.Fatalf("private wire accepted a domain change: %v", err)
	}
}

func TestPrivateDevWireVerifiesRuntimeBeforeInvokingBackend(t *testing.T) {
	stage := t.TempDir()
	writeDevFixture(t, stage, "package.json", `{"dependencies":{"@groot/typescript-runtime":"file:./.groot/runtime/typescript"}}`)
	writeDevFixture(t, stage, "package-lock.json", `{"packages":{"":{"dependencies":{"@groot/typescript-runtime":"file:./.groot/runtime/typescript"}},"node_modules/@groot/typescript-runtime":{"resolved":".groot/runtime/typescript","link":true}}}`)
	err := checkTypeScriptDevCandidate(stage, "groot", func(string, ...string) error {
		t.Fatal("backend ran on a broken bundle")
		return nil
	})
	if err == nil || !strings.Contains(err.Error(), "pinned Groot runtime manifest is missing") {
		t.Fatalf("unexpected verification error: %v", err)
	}
}

func TestPrivateDevCheckRefusesSourceChangesByProjectScripts(t *testing.T) {
	framework := t.TempDir()
	writeDevFixture(t, framework, "backends/typescript/src/scaffold.ts", "")
	t.Setenv("GROOT_FRAMEWORK", framework)
	for _, tc := range []struct {
		name, file, before, after string
		reject                    bool
	}{
		{"same size edit", "src/domain/price.ts", "ten", "one", true},
		{"new source", "src/domain/more.ts", "", "more", true},
		{"deleted contract", "api/openapi.json", "{}", "", true},
		{"workflow", "src/modules/shop/groot.model.yaml", "before", "after", true},
		{"compiler output", "dist/index.js", "", "output", false},
		{"incremental state", "tsconfig.tsbuildinfo", "", "state", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			stage := t.TempDir()
			if tc.before != "" {
				writeDevFixture(t, stage, tc.file, tc.before)
			}
			calls := 0
			err := checkTypeScriptDevCandidate(stage, "groot", func(program string, args ...string) error {
				calls++
				if program == "node" && calls == 1 {
					return nil
				}
				if program != "groot" || len(args) != 1 || args[0] != "check" {
					t.Fatalf("unexpected command: %s %v", program, args)
				}
				if tc.after == "" {
					return os.Remove(filepath.Join(stage, tc.file))
				}
				writeDevFixture(t, stage, tc.file, tc.after)
				return nil
			})
			if calls != 2 || tc.reject != (err != nil) || err != nil && !strings.Contains(err.Error(), tc.file) {
				t.Fatalf("got %d calls and %v", calls, err)
			}
		})
	}
}

func writeDevFixture(t *testing.T, root, path, content string) {
	t.Helper()
	path = filepath.Join(root, path)
	if err := os.MkdirAll(filepath.Dir(path), 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0644); err != nil {
		t.Fatal(err)
	}
}
