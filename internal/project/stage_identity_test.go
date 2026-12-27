package project

import (
	"os"
	"path/filepath"
	"testing"
)

func legacyGoDirectory(t *testing.T, dir string) {
	t.Helper()
	if err := os.MkdirAll(dir, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "go.mod"), []byte("module example.com/service\n"), 0600); err != nil {
		t.Fatal(err)
	}
}

func TestLegacyIdentitySurvivesNestedPrivateStages(t *testing.T) {
	source := filepath.Join(t.TempDir(), "legacy-orders")
	legacyGoDirectory(t, source)
	manifest, err := Load(source)
	if err != nil || manifest.Name != "legacy-orders" || !manifest.Legacy {
		t.Fatalf("legacy source = %+v, %v", manifest, err)
	}
	for _, pattern := range []string{".groot-plan-", ".groot-stage-"} {
		dir, err := os.MkdirTemp(t.TempDir(), pattern)
		if err != nil {
			t.Fatal(err)
		}
		legacyGoDirectory(t, dir)
		t.Chdir(dir)
		root, err := os.OpenRoot(".")
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { root.Close() })
		if err := PreserveLegacyIdentity(root, manifest); err != nil {
			t.Fatal(err)
		}
		if got, err := Load(dir); err != nil || got != manifest {
			t.Fatalf("staged manifest = %+v, %v, want %+v", got, err, manifest)
		}
		if _, err := root.Lstat("groot.yaml"); !os.IsNotExist(err) {
			t.Fatalf("expected no staged manifest, got %v", err)
		}
		if err := PreserveLegacyIdentity(root, manifest); !os.IsExist(err) {
			t.Fatalf("accepted existing hint: %v", err)
		}
		manifest, err = Load(dir)
		if err != nil {
			t.Fatal(err)
		}
		if !IsStagedLegacyIdentity(root, stagedIdentity) {
			t.Fatal("a relative root failed to recognize its staged identity")
		}
		if err := RemoveVerifiedLegacyIdentity(".", manifest); err != nil {
			t.Fatal(err)
		}
		if _, err := root.Lstat(stagedIdentity); !os.IsNotExist(err) {
			t.Fatalf("expected staged identity hint to be removed, got %v", err)
		}
	}
}

func TestLegacyIdentityRejectsUntrustedStageHints(t *testing.T) {
	parent := t.TempDir()
	normal := filepath.Join(parent, "regular")
	legacyGoDirectory(t, normal)
	if err := os.Mkdir(filepath.Join(normal, ".groot"), 0700); err != nil {
		t.Fatal(err)
	}
	hidden := filepath.Join(normal, stagedIdentity)
	if err := os.WriteFile(hidden, []byte("outside"), 0600); err != nil {
		t.Fatal(err)
	}
	got, err := Load(normal)
	if err != nil || got.Name != "regular" {
		t.Fatalf("ordinary project used a private hint: %+v, %v", got, err)
	}
	if err := RemoveVerifiedLegacyIdentity(normal, got); err == nil {
		t.Fatal("ordinary project accepted staged identity removal")
	}
	if data, err := os.ReadFile(hidden); err != nil || string(data) != "outside" {
		t.Fatalf("ordinary project hint was modified: %q, %v", data, err)
	}

	for _, scenario := range []string{"symlink", "symlink-directory", "stale-mode", "invalid-name"} {
		t.Run(scenario, func(t *testing.T) {
			stage, err := os.MkdirTemp(parent, ".groot-stage-")
			if err != nil {
				t.Fatal(err)
			}
			legacyGoDirectory(t, stage)
			dir := filepath.Join(stage, ".groot")
			hint := filepath.Join(stage, stagedIdentity)
			if scenario != "symlink-directory" {
				if err := os.Mkdir(dir, 0700); err != nil {
					t.Fatal(err)
				}
			}
			switch scenario {
			case "symlink":
				err = os.Symlink(hidden, hint)
			case "symlink-directory":
				err = os.Symlink(filepath.Dir(hidden), dir)
			case "stale-mode":
				err = os.WriteFile(hint, []byte("outside"), 0644)
			case "invalid-name":
				err = os.WriteFile(hint, []byte("../outside"), 0600)
			}
			if err != nil {
				t.Fatal(err)
			}
			if _, err := Load(stage); err == nil {
				t.Fatal("accepted untrusted staged identity")
			}
		})
	}
}
