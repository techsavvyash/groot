package main

import (
	"archive/zip"
	"bytes"
	"io/fs"
	"os"
	"path/filepath"
	"testing"
)

func TestArchiveMatchesCheckout(t *testing.T) {
	root := filepath.Join("..", "..", "..", "..")
	actual, err := os.ReadFile(filepath.Join(root, archivePath))
	if err != nil {
		t.Fatal(err)
	}
	expected, err := pack(root)
	if err != nil {
		t.Fatal(err)
	}
	// Different Go releases may use different deflate encodings. Compare
	// the ordered files the CLI will extract instead of the compressed bytes.
	open := func(data []byte) *zip.Reader {
		t.Helper()
		r, err := zip.NewReader(bytes.NewReader(data), int64(len(data)))
		if err != nil {
			t.Fatal(err)
		}
		return r
	}
	got, want := open(actual), open(expected)
	const regenerate = "run go run ./internal/toolkit/cmd/pack at the repository root"
	if len(got.File) != len(want.File) {
		t.Fatalf("embedded toolkit contains %d files, want %d. %s", len(got.File), len(want.File), regenerate)
	}
	for i, file := range want.File {
		if got.File[i].Name != file.Name || got.File[i].Mode() != file.Mode() {
			t.Fatalf("unexpected embedded toolkit entry %q, expected %q. %s", got.File[i].Name, file.Name, regenerate)
		}
		contents, err := fs.ReadFile(want, file.Name)
		if err != nil {
			t.Fatal(err)
		}
		embedded, err := fs.ReadFile(got, file.Name)
		if err != nil || !bytes.Equal(contents, embedded) {
			t.Errorf("embedded toolkit file %s is stale. %s", file.Name, regenerate)
		}
	}
}
