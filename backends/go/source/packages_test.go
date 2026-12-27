package source

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"

	"golang.org/x/tools/go/packages"
)

func newLoadFixture(t *testing.T) string {
	t.Helper()
	root := t.TempDir()
	fixtures := map[string]string{
		"go.mod": "module example.test/reader\n\ngo 1.25.0\n",
		"a/a.go": "package a\nconst Original = 1\n",
		"b/b.go": "package b\nconst Original = 2\n",
	}
	for name, content := range fixtures {
		file := filepath.Join(root, name)
		if err := os.MkdirAll(filepath.Dir(file), 0755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(file, []byte(content), 0644); err != nil {
			t.Fatal(err)
		}
	}
	return root
}

func loadTestPackages(t *testing.T, loader *Loader, root string, patterns ...string) []*packages.Package {
	t.Helper()
	pkgs, err := loader.Load(root, patterns...)
	if err != nil {
		t.Fatal(err)
	}
	return pkgs
}

func TestOmittedLoaderDoesNotSharePackages(t *testing.T) {
	t.Setenv("GOWORK", "off")
	root := newLoadFixture(t)
	var loader *Loader
	if err := loader.Context().Err(); err != nil {
		t.Fatal(err)
	}
	first := loadTestPackages(t, loader, root, "./a")[0]
	if err := os.WriteFile(filepath.Join(root, "a", "a.go"), []byte("package a\nconst Updated = 2\n"), 0644); err != nil {
		t.Fatal(err)
	}
	second := loadTestPackages(t, loader, root, "./a")[0]
	if first == second || second.Types.Scope().Lookup("Updated") == nil {
		t.Fatal("an omitted loader reused stale package facts")
	}
}

func TestLoaderReusesSuccessfulLoadsAndClonesSlices(t *testing.T) {
	t.Setenv("GOWORK", "off")
	root := newLoadFixture(t)
	loader := new(Loader)
	first := loadTestPackages(t, loader, root, "./a", "./b")
	a, b := first[0], first[1]
	first[0] = nil
	second := loadTestPackages(t, loader, root+string(filepath.Separator)+".", "./a", "./b")
	if second[0] != a || second[1] != b {
		t.Fatal("identical request should reuse packages without sharing the result slice")
	}
	second[1] = nil
	if third := loadTestPackages(t, loader, root, "./a", "./b"); third[1] != b {
		t.Fatal("cache hit exposes its stored slice")
	}
	for _, pkg := range loadTestPackages(t, loader, root, "./b", "./a") {
		if pkg == a || pkg == b {
			t.Fatal("reordered patterns reused a different request")
		}
	}
	if other := loadTestPackages(t, loader, newLoadFixture(t), "./a", "./b"); other[0] == a || other[1] == b {
		t.Fatal("the same pattern list reused evidence from a different project")
	}
}

func TestLoaderFreshPassAfterEdit(t *testing.T) {
	t.Setenv("GOWORK", "off")
	root := newLoadFixture(t)
	before := loadTestPackages(t, new(Loader), root, "./a")[0]
	if err := os.WriteFile(filepath.Join(root, "a", "a.go"), []byte("package a\nconst Revised = 3\n"), 0644); err != nil {
		t.Fatal(err)
	}
	after := loadTestPackages(t, new(Loader), root, "./a")[0]
	if before.Types.Scope().Lookup("Original") == nil || after.Types.Scope().Lookup("Revised") == nil || after.Types.Scope().Lookup("Original") != nil {
		t.Fatal("fresh pass did not reflect source edit")
	}
}

func TestLoaderDoesNotCacheDiscoveryOrTypeErrors(t *testing.T) {
	t.Setenv("GOWORK", "off")
	root := newLoadFixture(t)
	loader := new(Loader)
	for range 2 {
		if _, err := loader.Load(root, "./missing"); err == nil {
			t.Fatal("expected discovery error")
		}
	}
	if len(loader.loaded) != 0 {
		t.Fatal("cached a failed discovery")
	}
	if err := os.WriteFile(filepath.Join(root, "a", "a.go"), []byte("package a\nvar Bad int = \"wrong\"\n"), 0644); err != nil {
		t.Fatal(err)
	}
	first := loadTestPackages(t, loader, root, "./a")[0]
	second := loadTestPackages(t, loader, root, "./a")[0]
	if len(first.Errors) == 0 || len(second.Errors) == 0 || first == second || len(loader.loaded) != 0 {
		t.Fatal("expected type errors to remain available to callers without being cached")
	}
}

func TestLoaderHonorsCancellationOnCacheHit(t *testing.T) {
	t.Setenv("GOWORK", "off")
	root := newLoadFixture(t)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	loader := NewLoader(ctx)
	loadTestPackages(t, loader, root, "./a")
	cancel()
	if pkgs, err := loader.Load(root, "./a"); pkgs != nil || !errors.Is(err, context.Canceled) {
		t.Fatalf("cancelled Load = %v, %v", pkgs, err)
	}
}

func TestLoadCapturedReadsFreshBytes(t *testing.T) {
	t.Setenv("GOWORK", "off")
	root := newLoadFixture(t)
	file := filepath.Join(root, "a", "a.go")
	typed := loadTestPackages(t, new(Loader), root, "./a")[0]
	for _, content := range []string{"package a\nconst First = 1\n", "package a\nconst Second = 2\n"} {
		if err := os.WriteFile(file, []byte(content), 0644); err != nil {
			t.Fatal(err)
		}
		pkgs, captured, err := LoadCaptured(root, "./a")
		if err != nil {
			t.Fatal(err)
		}
		if len(pkgs) != 1 || pkgs[0] == typed || string(captured[file]) != content {
			t.Fatalf("captured package did not include current source: %q", captured[file])
		}
	}
}
