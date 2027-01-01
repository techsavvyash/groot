//go:build darwin || linux

package cli

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/techsavvyash/groot/internal/planning"
	"github.com/techsavvyash/groot/internal/project"
)

func TestPublishApplicationDoesNotReplaceExistingDirectory(t *testing.T) {
	dir := t.TempDir()
	root, err := os.OpenRoot(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()
	for _, name := range []string{"stage/payments", "payments"} {
		if err := root.MkdirAll(name, 0755); err != nil {
			t.Fatal(err)
		}
	}
	if err := root.WriteFile("stage/payments/reviewed", []byte("artifact"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := publishApplication(root, "stage/payments", "payments"); !errors.Is(err, os.ErrExist) {
		t.Fatalf("publish over an existing project = %v", err)
	}
	if _, err := root.Stat("stage/payments/reviewed"); err != nil {
		t.Fatal(err)
	}
	if err := root.Remove("payments"); err != nil {
		t.Fatal(err)
	}
	if err := publishApplication(root, "stage/payments", "payments"); err != nil {
		t.Fatal(err)
	}
	if got, err := os.ReadFile(filepath.Join(dir, "payments", "reviewed")); err != nil || string(got) != "artifact" {
		t.Fatalf("published content = %q, %v", got, err)
	}
}

func TestPlanExistingApplicationRefusesDifferentGoModule(t *testing.T) {
	dir := t.TempDir()
	if err := project.Scaffold(dir, project.Default("payments", "go")); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "go.mod"), []byte("module example.org/current\n"), 0644); err != nil {
		t.Fatal(err)
	}
	spec := planning.Spec{Application: &planning.Application{Name: "payments", Language: "go", Module: "example.org/reviewed"}}
	if _, err := planExistingApplication(dir, spec, planRunner{}, "", false); err == nil ||
		!strings.Contains(err.Error(), "existing Go module does not match") {
		t.Fatalf("existing project with the wrong module path: %v", err)
	}
}

func TestPlanHonorsChildProjectLock(t *testing.T) {
	dir := t.TempDir()
	unlock, err := lockLayout(dir, true)
	if err != nil {
		t.Fatal(err)
	}
	defer unlock()
	spec := planning.Spec{Application: &planning.Application{Name: "payments", Language: "go"}}
	if _, err := planExistingApplication(dir, spec, planRunner{}, "", false); err == nil || !strings.Contains(err.Error(), "project is busy") {
		t.Fatalf("plan against a child being cleaned: %v", err)
	}
}
