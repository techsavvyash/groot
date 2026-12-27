package cli

import (
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func TestNewPinnedStarterRollsBackNativeFailure(t *testing.T) {
	requireAtomicNew(t)
	workspace := t.TempDir()
	t.Chdir(workspace)
	framework := filepath.Join(t.TempDir(), "framework with spaces")
	bin := t.TempDir()
	writeNewFixture(t, framework, "runtimes/go/go.mod", "module github.com/techsavvyash/groot/runtimes/go\n", 0644)
	writeNewFixture(t, framework, "runtimes/typescript/package.json", `{"name":"@groot/typescript-runtime"}`, 0644)
	writeNewFixture(t, framework, "runtimes/typescript/dist/index.js", "export {}\n", 0644)
	writeNewFixture(t, framework, "runtimes/typescript/dist/index.d.ts", "export {}\n", 0644)
	writeNewFixture(t, framework, "backends/typescript/src/scaffold.ts", "", 0644)
	writeNewFixture(t, bin, "go", "#!/bin/sh\n[ -f go.mod ] || exit 28\nexit 27\n", 0755)
	writeNewFixture(t, bin, "node", `#!/bin/sh
set -eu
[ "$1" = "$EXPECTED_FRAMEWORK/backends/typescript/src/scaffold.ts" ]
[ "$2" = new ]
[ "$4" = --pinned ]
mkdir "$3"
printf '%s\n' '{"dependencies":{"@groot/typescript-runtime":"file:../../runtime"}}' > "$3/package.json"
`, 0755)
	writeNewFixture(t, bin, "npm", "#!/bin/sh\n[ -f .groot/runtime/manifest.json ] || exit 28\nexit 27\n", 0755)
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	t.Setenv("EXPECTED_FRAMEWORK", framework)

	for _, language := range []string{"go", "typescript"} {
		t.Run(language, func(t *testing.T) {
			err := newProject([]string{"shipping", "--lang", language, "--framework", framework, "--pin-runtime"})
			if err == nil || !strings.Contains(err.Error(), "exit status 27") {
				t.Fatalf("expected injected native failure after creating files, got %v", err)
			}
			entries, err := os.ReadDir(workspace)
			if err != nil || len(entries) != 0 {
				t.Fatalf("failed creation left workspace entries: %v (%v)", entries, err)
			}
		})
	}
}

func TestNewPinnedStarterDoesNotReplaceDestination(t *testing.T) {
	requireAtomicNew(t)
	for _, target := range []string{"directory", "symlink", "concurrent-directory"} {
		t.Run(target, func(t *testing.T) {
			parent := t.TempDir()
			destination := filepath.Join(parent, "shipping")
			existing := func() {
				switch target {
				case "symlink":
					if err := os.Symlink("missing", destination); err != nil {
						t.Fatal(err)
					}
				default:
					if err := os.Mkdir(destination, 0755); err != nil {
						t.Fatal(err)
					}
				}
			}
			concurrent := target == "concurrent-directory"
			if !concurrent {
				existing()
			}
			called := false
			err := stageNewProject(parent, "shipping", func(stage string) error {
				called = true
				writeNewFixture(t, stage, "shipping/starter", "new", 0644)
				existing()
				return nil
			})
			if called != concurrent || !errors.Is(err, os.ErrExist) {
				t.Fatalf("create called=%v, error=%v", called, err)
			}
			info, err := os.Lstat(destination)
			if err != nil || info.IsDir() != (target != "symlink") {
				t.Fatalf("target changed: %v (%v)", info, err)
			}
			if info.IsDir() {
				entries, err := os.ReadDir(destination)
				if err != nil || len(entries) != 0 {
					t.Fatalf("target overwritten: %v (%v)", entries, err)
				}
			}
			entries, err := os.ReadDir(parent)
			if err != nil || len(entries) != 1 {
				t.Fatalf("failed creation left sibling files: %v (%v)", entries, err)
			}
		})
	}
}

func requireAtomicNew(t *testing.T) {
	t.Helper()
	if runtime.GOOS != "darwin" && runtime.GOOS != "linux" {
		t.Skip("requires atomic directory publication")
	}
}

func writeNewFixture(t *testing.T, parent, path, data string, mode os.FileMode) {
	t.Helper()
	path = filepath.Join(parent, path)
	if err := os.MkdirAll(filepath.Dir(path), 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(data), mode); err != nil {
		t.Fatal(err)
	}
}
