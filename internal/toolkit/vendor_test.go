package toolkit

import (
	"os"
	"path/filepath"
	"testing"
)

func TestPinnedGoRuntimeIncludesOnlyEmbeddedMigration(t *testing.T) {
	for path, want := range map[string]bool{
		"storage/postgres.sql":   true,
		"storage/schema.go":      true,
		"storage/schema_test.go": false,
		"storage/local.sql":      false,
		"example/postgres.sql":   false,
	} {
		if runtimeAsset(path, "go") != want {
			t.Errorf("runtimeAsset(%q, go) should be %t", path, want)
		}
	}
}

func TestMissingPinnedRuntimeManifestIsRejected(t *testing.T) {
	for _, language := range []string{"go", "typescript"} {
		t.Run(language, func(t *testing.T) {
			dir := t.TempDir()
			if language == "go" {
				if err := os.WriteFile(filepath.Join(dir, "go.mod"), []byte("module example.org/shop\n\nreplace "+goRuntimeModule+" => ./.groot/runtime/go\n"), 0644); err != nil {
					t.Fatal(err)
				}
			} else {
				pkg := `{"dependencies":{"@groot/typescript-runtime":"file:./.groot/runtime/typescript"}}`
				lock := `{"packages":{"":{"dependencies":{"@groot/typescript-runtime":"file:./.groot/runtime/typescript"}},"node_modules/@groot/typescript-runtime":{"resolved":".groot/runtime/typescript","link":true}}}`
				for name, data := range map[string]string{"package.json": pkg, "package-lock.json": lock} {
					if err := os.WriteFile(filepath.Join(dir, name), []byte(data), 0644); err != nil {
						t.Fatal(err)
					}
				}
			}
			root, err := os.OpenRoot(dir)
			if err != nil {
				t.Fatal(err)
			}
			defer root.Close()
			if err := VerifyBundle(root, language); err == nil {
				t.Fatal("missing ledger accepted")
			}
		})
	}
}
