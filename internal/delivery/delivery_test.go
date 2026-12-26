package delivery

import (
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/techsavvyash/groot/internal/filetree"
	"github.com/techsavvyash/groot/internal/modelquery"
)

func TestPublishOwnsOnlyArtifactsAndChecksStaleness(t *testing.T) {
	dir := t.TempDir()
	root, err := os.OpenRoot(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()
	if err := root.MkdirAll("node_modules/@groot/typescript-runtime/dist", 0755); err != nil {
		t.Fatal(err)
	}
	if err := root.MkdirAll("dist", 0755); err != nil {
		t.Fatal(err)
	}
	if err := root.WriteFile("dist/unrelated.txt", []byte("user output"), 0644); err != nil {
		t.Fatal(err)
	}
	source, err := SourceDigest(root, "typescript")
	if err != nil {
		t.Fatal(err)
	}
	meta := Metadata{Version: 1, CLI: "test", IR: "2.0", Runtime: "0.0.0", Language: "typescript", Project: "shop", Entrypoint: "dist/app/index.js", SourceSHA256: source}
	model := modelquery.Record{"errors": []any{}}
	index := filetree.ExistingFile([]byte("export {}\n"), 0644)
	contracts := Contracts{"openapi.json": []byte(`{"openapi":"3.1.0","paths":{}}`)}
	build := func() error {
		return Publish(root, meta, model, map[string]filetree.File{"dist/app/index.js": index}, contracts, map[string]filetree.File{"dist/index.js": index})
	}
	if err := build(); err != nil {
		t.Fatal(err)
	}
	before, err := root.ReadFile(ManifestPath)
	if err != nil {
		t.Fatal(err)
	}
	if err := build(); err != nil {
		t.Fatal(err)
	}
	after, err := root.ReadFile(ManifestPath)
	if err != nil || !reflect.DeepEqual(before, after) {
		t.Fatal("repeated delivery changed the manifest")
	}
	if err := Verify(root, "typescript", "shop", "test", "0.0.0", model); err != nil {
		t.Fatal(err)
	}
	if err := root.WriteFile("dist/app/index.js", []byte("unexpected"), 0644); err != nil {
		t.Fatal(err)
	}
	if err := build(); err == nil || !strings.Contains(err.Error(), "modified") {
		t.Fatalf("tampered output: %v", err)
	}
	if err := Verify(root, "typescript", "shop", "test", "0.0.0"); err == nil {
		t.Fatal("doctor accepted a modified artifact")
	}
	if body, err := root.ReadFile(filepath.Join("dist", "unrelated.txt")); err != nil || string(body) != "user output" {
		t.Fatal("unrelated file changed")
	}
}
