package filetree

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
)

func TestApplyStagesWritesAndRollbacksPrivately(t *testing.T) {
	dir := t.TempDir()
	root, err := os.OpenRoot(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()
	original := ExistingFile([]byte("mine"), 0600)
	update := ExistingFile([]byte("generated"), 0644)
	for _, name := range []string{"groot.yaml", "application.yaml"} {
		if err := root.WriteFile(name, original.Data, 0600); err != nil {
			t.Fatal(err)
		}
	}
	set := Change{Path: "groot.yaml", Old: original, New: update}
	remove := Change{Path: "application.yaml", Old: original}

	// Simulate a disappearing input after the first two edits are published.
	if err := Apply(root, []Change{set, remove, remove}); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("unexpected publication failure: %v", err)
	}
	for _, name := range []string{"groot.yaml", "application.yaml"} {
		got, err := Read(root, name)
		if err != nil || !got.Equal(original) {
			t.Fatalf("did not restore %s: %v", name, err)
		}
	}
	if entries, err := os.ReadDir(dir); err != nil || len(entries) != 2 {
		t.Fatalf("left scratch files after rollback: %v, %v", entries, err)
	}
	// A symlink under the project must prevent even root-level writes.
	external := t.TempDir()
	if err := root.MkdirAll(TempPath, 0700); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(dir, TempPath, "staging")
	if err := os.Symlink(external, link); err != nil {
		t.Fatal(err)
	}
	if err := Apply(root, []Change{set, remove}); err == nil {
		t.Fatal("accepted redirected write stage")
	}
	if entries, err := os.ReadDir(external); err != nil || len(entries) != 0 {
		t.Fatalf("escaped staging directory: %v, %v", entries, err)
	}
	if err := os.Remove(link); err != nil {
		t.Fatal(err)
	}
	if err := Apply(root, []Change{set, remove}); err != nil {
		t.Fatal(err)
	}
	if got, err := Read(root, set.Path); err != nil || !got.Equal(update) {
		t.Fatalf("missing replacement: %v", err)
	}
	if _, err := root.Stat(remove.Path); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("did not remove old file: %v", err)
	}
	if entries, err := os.ReadDir(filepath.Join(dir, TempPath)); err != nil || len(entries) != 0 {
		t.Fatalf("did not leave pre-existing tmp empty: %v, %v", entries, err)
	}
}

func TestStageOutlivesOriginalProjectHandle(t *testing.T) {
	dir := t.TempDir()
	root, err := os.OpenRoot(dir)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := NewStage(root, "../outside-"); err == nil {
		t.Fatal("accepted relative prefix")
	}
	stage, err := NewStage(root, "dev-")
	root.Close()
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(stage.Dir, "service"), []byte("build"), 0600); err != nil {
		t.Fatal(err)
	}
	stage.Close()
	if _, err := os.Stat(filepath.Join(dir, ".groot")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("scratch directory survived Close: %v", err)
	}
}
