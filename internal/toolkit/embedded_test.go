package toolkit

import (
	"archive/zip"
	"bytes"
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"runtime/debug"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
)

func vendorTestArchive(t *testing.T, names ...string) []byte {
	t.Helper()
	var output bytes.Buffer
	writer := zip.NewWriter(&output)
	for _, name := range names {
		header := &zip.FileHeader{Name: name}
		mode := fs.FileMode(0644)
		if name == "link" {
			mode |= fs.ModeSymlink
		}
		header.SetMode(mode)
		file, err := writer.CreateHeader(header)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := file.Write([]byte("fixture")); err != nil {
			t.Fatal(err)
		}
	}
	if err := writer.Close(); err != nil {
		t.Fatal(err)
	}
	return output.Bytes()
}

func sourceTestArchive(t *testing.T) []byte {
	return vendorTestArchive(t, "package.json", "package-lock.json", "runtimes/go/go.mod",
		"backends/typescript/src/scaffold.ts", "backends/typescript/src/protocol-cli.ts",
		"runtimes/typescript/package.json", "runtimes/typescript-storage/package.json",
		"examples/books-go/go.mod")
}

func TestToolkitArchiveRejectsUnsafePaths(t *testing.T) {
	for _, entries := range [][]string{
		{"../escape"}, {"/absolute"}, {"a/../b"}, {"C:/drive"}, {"a\\b"},
		{"a/file", "A/other"}, {"a/file", "a/file"}, {"link"},
	} {
		if err := unpackToolkit(t.TempDir(), vendorTestArchive(t, entries...)); err == nil {
			t.Errorf("accepted invalid archive entries %q", entries)
		}
	}
}

func TestToolkitCacheRetryAndReuse(t *testing.T) {
	cache, archive := t.TempDir(), sourceTestArchive(t)
	source, err := cachedToolkit(cache, archive, "source", true, func(dir string) error { return nil })
	if err != nil {
		t.Fatal(err)
	}
	fail := errors.New("build failed")
	reject := func(dir string) error { return fail }
	if _, err := cachedToolkit(cache, archive, "typescript", false, reject); err == nil || errors.Is(err, fail) {
		t.Fatalf("offline setup unexpectedly ran: %v", err)
	}
	if _, err := cachedToolkit(cache, archive, "typescript", true, reject); !errors.Is(err, fail) {
		t.Fatalf("failed setup returned %v", err)
	}
	entries, err := os.ReadDir(filepath.Dir(source))
	if err != nil {
		t.Fatal(err)
	}
	for _, entry := range entries {
		if entry.IsDir() && entry.Name() != filepath.Base(source) {
			t.Fatalf("failed setup left %s in the cache", entry.Name())
		}
	}
	build := func(dir string) error {
		files := []string{
			"node_modules/typescript/package.json",
			"runtimes/typescript/dist/index.js", "runtimes/typescript/dist/index.d.ts",
			"runtimes/typescript-storage/dist/index.js", "runtimes/typescript-storage/dist/index.d.ts",
		}
		for _, file := range files {
			dest := filepath.Join(dir, file)
			if err := os.MkdirAll(filepath.Dir(dest), 0755); err != nil {
				return err
			}
			if err := os.WriteFile(dest, []byte("fixture"), 0644); err != nil {
				return err
			}
		}
		return nil
	}
	prepared, err := cachedToolkit(cache, archive, "typescript", true, build)
	if err != nil || prepared == source {
		t.Fatalf("prepared TypeScript cache = %q, %v", prepared, err)
	}
	for _, online := range []bool{false, true} {
		got, err := cachedToolkit(cache, archive, "typescript", online, reject)
		if err != nil || got != prepared {
			t.Fatalf("reused TypeScript cache = %q, %v", got, err)
		}
	}
	for _, change := range []struct {
		dir, kind, name, want string
	}{
		{source, "source", "examples/books-go/go.mod", "modified toolkit file"},
		{source, "source", "runtimes/go/injected.go", "unexpected toolkit path"},
		{prepared, "typescript", "backends/typescript/src/scaffold.ts", "modified toolkit file"},
		{prepared, "typescript", "runtimes/typescript/dist/index.js", "output differs"},
		{prepared, "typescript", "runtimes/typescript-storage/dist/extra.js", "output differs"},
	} {
		name := filepath.Join(change.dir, change.name)
		if err := os.WriteFile(name, []byte("changed"), 0644); err != nil {
			t.Fatal(err)
		}
		_, err := cachedToolkit(cache, archive, change.kind, true, reject)
		if err == nil || !strings.Contains(err.Error(), change.dir) || !strings.Contains(err.Error(), change.want) {
			t.Fatalf("cache accepted change to %s: %v", change.name, err)
		}
		if strings.HasSuffix(change.name, "extra.js") || strings.HasSuffix(change.name, "injected.go") {
			if err := os.Remove(name); err != nil {
				t.Fatal(err)
			}
		} else if err := os.WriteFile(name, []byte("fixture"), 0644); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Remove(filepath.Join(source, "package.json")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(prepared, "package.json"), filepath.Join(source, "package.json")); err != nil {
		t.Fatal(err)
	}
	if _, err := cachedToolkit(cache, archive, "source", true, reject); err == nil || errors.Is(err, fail) {
		t.Fatalf("compromised cache check returned %v", err)
	}
}

func TestToolkitCacheConcurrentPublication(t *testing.T) {
	if runtime.GOOS != "darwin" && runtime.GOOS != "linux" {
		t.Skip("serialized publication requires file locks")
	}
	cache, archive := t.TempDir(), sourceTestArchive(t)
	var calls atomic.Int32
	var wait sync.WaitGroup
	for range 5 {
		wait.Go(func() {
			_, err := cachedToolkit(cache, archive, "source", true, func(dir string) error {
				calls.Add(1)
				return nil
			})
			if err != nil {
				t.Error(err)
			}
		})
	}
	wait.Wait()
	if got := calls.Load(); got != 1 {
		t.Fatalf("cache setup called %d times", got)
	}
}

func TestToolkitVersion(t *testing.T) {
	if version := installedModuleVersion(debug.Module{Version: "v0.1.0-1+dirty"}); version != "" {
		t.Fatalf("checkout version mistaken for installed module: %s", version)
	}
	if version := installedModuleVersion(debug.Module{Version: "v0.1.0", Sum: "h1:test"}); version != "v0.1.0" {
		t.Fatalf("installed module version = %s", version)
	}
	revision, release := Revision, ReleaseVersion
	t.Cleanup(func() { Revision, ReleaseVersion = revision, release })
	Revision, ReleaseVersion = "abcdef", ""
	if Version() != "0.0.0+abcdef" || CurrentRevision() != "abcdef" {
		t.Fatal("source installer version changed")
	}
	ReleaseVersion = "v0.1.0"
	if Version() != "v0.1.0" || CurrentRevision() != digest(toolkitArchive) {
		t.Fatal("standalone release tag or archive revision is missing")
	}
	checkout := t.TempDir()
	if err := unpackToolkit(checkout, sourceTestArchive(t)); err != nil {
		t.Fatal(err)
	}
	got, err := FindForLanguage(checkout, "typescript")
	if err != nil || got != checkout {
		t.Fatalf("explicit checkout lost precedence: %q, %v", got, err)
	}
}

func TestToolkitEmbeddedSourcePinsGoWithoutNode(t *testing.T) {
	cache := t.TempDir()
	t.Setenv("XDG_CACHE_HOME", cache)
	t.Setenv("LOCALAPPDATA", cache)
	t.Setenv("HOME", cache)
	t.Setenv("GROOT_FRAMEWORK", "")
	t.Setenv("PATH", t.TempDir())
	release := ReleaseVersion
	t.Cleanup(func() { ReleaseVersion = release })
	ReleaseVersion = "v0.1.0"
	if Version() != "v0.1.0" {
		t.Fatal("release tag is missing")
	}
	entries, err := os.ReadDir(cache)
	if err != nil || len(entries) != 0 {
		t.Fatalf("version read populated cache: %v, %v", entries, err)
	}
	source, err := Find("")
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"books.template.json", "books-go/go.mod", "books-ts/package.json", "books-go/groot.yaml", "books-ts/groot.yaml", "books-ts/.groot/state.json"} {
		if _, err := os.Stat(filepath.Join(source, "examples", name)); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := os.Stat(filepath.Join(source, "node_modules")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("unexpected dependencies in the source toolkit: %v", err)
	}
	project := t.TempDir()
	if err := os.WriteFile(filepath.Join(project, "go.mod"), []byte("module example.org/shop\n"), 0644); err != nil {
		t.Fatal(err)
	}
	if err := Vendor(project, source, "go"); err != nil {
		t.Fatal(err)
	}
	root, err := os.OpenRoot(project)
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()
	if err := VerifyBundle(root, "go"); err != nil {
		t.Fatal(err)
	}
	manifest, err := root.ReadFile(bundleManifest)
	if err != nil {
		t.Fatal(err)
	}
	var pins bundle
	if err := json.Unmarshal(manifest, &pins); err != nil {
		t.Fatal(err)
	}
	if pins.Toolkit != CurrentRevision() || filepath.Base(source) != pins.Toolkit+"-source" {
		t.Fatalf("bundle revision %q does not match cache %q and release metadata %q", pins.Toolkit, source, CurrentRevision())
	}
	if _, err := FindForLanguage("", "typescript"); err == nil {
		t.Fatal("TypeScript toolkit unexpectedly prepared without Node")
	}
}
