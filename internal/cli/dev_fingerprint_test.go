package cli

import (
	"os"
	"path/filepath"
	"testing"
)

func TestDevFingerprintIgnoresLogsAndDeploymentValues(t *testing.T) {
	dir := t.TempDir()
	write := func(path, contents string) {
		t.Helper()
		name := filepath.Join(dir, path)
		if err := os.MkdirAll(filepath.Dir(name), 0755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(name, []byte(contents), 0644); err != nil {
			t.Fatal(err)
		}
	}
	write("groot.yaml", "version: 1\nname: watch\nlanguage: go\nconfig:\n  directory: deployment/values\n")
	write("app.go", "package watch\n")
	original, err := devFingerprint(dir, "config")
	if err != nil {
		t.Fatal(err)
	}
	write("local.log", "writing a diagnostic\n")
	write(".env", "SECRET=canary\n")
	write(".groot/live.json", "{}\n")
	write("deployment/values/debug.go", "ignored configuration directory\n")
	got, err := devFingerprint(dir, "config")
	if err != nil || got != original {
		t.Fatalf("non-source files changed fingerprint: %v", err)
	}
	write("app.go", "package watch\nvar Changed = true\n")
	got, err = devFingerprint(dir, "config")
	if err != nil || got == original {
		t.Fatalf("source edit failed to change fingerprint: %v", err)
	}
}
