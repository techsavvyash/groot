package starter

import (
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/techsavvyash/groot/internal/planning"
)

func data(t *testing.T, path string) string {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func TestPackageAndRename(t *testing.T) {
	toolkit := t.TempDir()
	if err := Package("../..", toolkit); err != nil {
		t.Fatal(err)
	}
	templates, err := List(toolkit)
	if err != nil || !slices.ContainsFunc(templates, func(item Summary) bool {
		return item.Name == "books" && slices.Equal(item.Languages, []string{"go", "typescript"})
	}) {
		t.Fatalf("discover installed templates: %v %v", templates, err)
	}
	for _, excluded := range []string{
		"README.md", "compare.mjs", "books-go/.env.example", "books-go/go.work", "books-go/api/openapi.json",
		"books-ts/.npmrc", "books-ts/node_modules", "books-ts/dist", "books-ts/config/local.yaml",
	} {
		if _, err := os.Lstat(filepath.Join(toolkit, "examples", excluded)); !os.IsNotExist(err) {
			t.Errorf("copied %s into toolkit", excluded)
		}
	}
	for _, lang := range []string{"go", "typescript"} {
		t.Run(lang, func(t *testing.T) {
			dir := filepath.Join(t.TempDir(), "store-front")
			app := planning.Application{Name: "store-front", Language: lang, Template: "books"}
			if lang == "go" {
				app.Module = "example.org/acme/ledger"
			}
			if err := Create(toolkit, "books", dir, app); err != nil {
				t.Fatal(err)
			}
			intent, err := planning.ParseApplication([]byte(data(t, filepath.Join(dir, "application.yaml"))))
			if err != nil || intent.Application == nil || *intent.Application != app || len(intent.Steps) == 0 {
				t.Fatalf("wrong application: %#v %v", intent.Application, err)
			}
			for _, file := range []string{"README.md", "AGENTS.md"} {
				if !strings.HasPrefix(data(t, filepath.Join(dir, file)), "# store-front") {
					t.Errorf("%s didn't follow the project name", file)
				}
			}
			read := func(path string) string { return data(t, filepath.Join(dir, path)) }
			if lang == "go" {
				b := read("internal/bootstrap/application.go")
				if !strings.Contains(b, app.Module+"/internal/invoices") || !strings.Contains(b, `"store-front"`) || !strings.HasPrefix(read("go.mod"), "module "+app.Module+"\n") {
					t.Fatal(b)
				}
			} else {
				if !strings.Contains(read("src/bootstrap/application.ts"), `name: "store-front"`) {
					t.Fatal("wrong native TypeScript application")
				}
				for _, file := range []string{"package.json", "package-lock.json"} {
					var pkg struct {
						Name     string
						Packages map[string]struct{ Name string }
					}
					if err := json.Unmarshal([]byte(read(file)), &pkg); err != nil || pkg.Name != app.Name || pkg.Packages != nil && pkg.Packages[""].Name != app.Name {
						t.Fatalf("%s: %s, %v", file, pkg.Name, err)
					}
				}
			}
			if err := Create(toolkit, "books", dir, app); !os.IsExist(err) {
				t.Fatalf("expected collision, got %v", err)
			}
		})
	}
}

func TestBooksProjectsDeclareTheSameSteps(t *testing.T) {
	read := func(project string) planning.Spec {
		t.Helper()
		raw := data(t, filepath.Join("..", "..", "examples", project, "application.yaml"))
		spec, err := planning.ParseApplication([]byte(raw))
		if err != nil {
			t.Fatal(err)
		}
		return spec
	}
	goApp, tsApp := read("books-go"), read("books-ts")
	if !reflect.DeepEqual(goApp.Steps, tsApp.Steps) {
		t.Fatal("the Books projects must declare the same operations and providers")
	}
}

func TestRejectUnreviewedSources(t *testing.T) {
	for _, file := range []string{".env", ".env.example", ".npmrc", "config/local.yaml", "../config/default.yaml", "test/../src/app.ts", "/etc/config.ts", `src/..\x.ts`, "src/node_modules/a.ts", "src/.git/a.ts", "internal/.groot/runtime.go", "src/dist/index.ts", "cmd/app.exe", "cmd/:foo.go"} {
		if validSource("go", file) || validSource("typescript", file) {
			t.Errorf("unexpected valid source %q", file)
		}
	}
	root := t.TempDir()
	base := filepath.Join(root, "examples")
	project := filepath.Join(base, "sample-go")
	if err := os.MkdirAll(project, 0755); err != nil {
		t.Fatal(err)
	}
	set := func(file, value string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(base, file), []byte(value), 0644); err != nil {
			t.Fatal(err)
		}
	}
	set("sample.template.json", `{"version":1,"description":"service","files":{"go":["application.yaml","../../private.go"]}}`)
	if _, err := List(root); err == nil {
		t.Fatal("accepted unsafe path")
	}
	set("sample.template.json", `{"version":1,"description":"service","files":{"go":["application.yaml","go.mod"]}}`)
	set("sample-go/application.yaml", "version: 1\n")
	if err := os.Symlink("application.yaml", filepath.Join(project, "go.mod")); err != nil {
		t.Fatal(err)
	}
	if err := Package(root, t.TempDir()); err == nil {
		t.Fatal("packaged symlink")
	}
	for _, name := range []string{"../sample", "other", "/sample", "sample"} {
		target := filepath.Join(t.TempDir(), "target")
		if err := Create(root, name, target, planning.Application{Name: "my-app", Language: "typescript"}); err == nil {
			t.Errorf("created invalid or unsupported template %q", name)
		}
		if _, err := os.Lstat(target); !os.IsNotExist(err) {
			t.Errorf("created destination for %q", name)
		}
	}
}

func TestRenamePreservesNativeLiterals(t *testing.T) {
	files := map[string][]byte{
		"go.mod": []byte("module example.com/books\n\ngo 1.25.0\n"),
		"internal/bootstrap/application.go": []byte(`package startup
import rt "external.com/runtime"
import "example.com/books/internal/core"
var App = rt.Application{Name: "books", Core: core.New("books")}
const Help = "example.com/books/internal/core"
`),
	}
	app := planning.Application{Name: "demo", Language: "go", Module: "example.org/demo"}
	if err := renameGo(files, "books", app); err != nil {
		t.Fatal(err)
	}
	src := string(files["internal/bootstrap/application.go"])
	for _, piece := range []string{`"external.com/runtime"`, `"example.org/demo/internal/core"`, `Name: "demo"`, `core.New("books")`, `const Help = "example.com/books/internal/core"`} {
		if !strings.Contains(src, piece) {
			t.Errorf("missing %s in %s", piece, src)
		}
	}
	for _, path := range []string{"github.com/techsavvyash/groot", "github.com/techsavvyash/groot/runtimes/go"} {
		app.Module = path
		if err := renameGo(files, "books", app); err == nil {
			t.Fatalf("accepted framework module %q", path)
		}
	}
}

func TestTargetPreservesReviewedSteps(t *testing.T) {
	raw := []byte(`version: 1
application: {name: books, language: go, template: books}
generate:
  - {kind: service, target: invoices/status}
  - {kind: http, target: invoices/status}
`)
	original, err := planning.ParseApplication(raw)
	if err != nil {
		t.Fatal(err)
	}
	app := planning.Application{Name: "ledger", Language: "typescript", Template: "books"}
	b, err := planning.WithTarget(raw, app)
	if err != nil {
		t.Fatal(err)
	}
	plan, err := planning.ParseApplication(b)
	if err != nil || plan.Application == nil || *plan.Application != app || !reflect.DeepEqual(plan.Steps, original.Steps) {
		t.Fatalf("changed reviewed steps: %s: %v", b, err)
	}
}
