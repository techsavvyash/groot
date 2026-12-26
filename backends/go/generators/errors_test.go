package scaffold

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	check "github.com/techsavvyash/groot/backends/go/analysis"
)

func TestGeneratedErrorCatalog(t *testing.T) {
	if testing.Short() {
		t.Skip("builds a generated Go application")
	}
	framework, err := filepath.Abs("../../..")
	must(t, err)
	t.Chdir(t.TempDir())
	t.Setenv("GOWORK", "off")
	must(t, New("shipping", "", framework))
	t.Chdir("shipping")
	for _, step := range [][]string{
		{"service", "payments/quote"},
		{"errors", "payments"},
		{"error", "payments/invalid-line", "--kind", "invalid"},
		{"error", "payments/store_unavailable", "--kind", "unavailable"},
		{"http", "payments/quote"},
	} {
		must(t, GenerateAt(".", step[0], step[1], step[2:]...))
	}
	must(t, Injector(".", true))
	run := func(args ...string) {
		t.Helper()
		if out, err := exec.CommandContext(t.Context(), "go", args...).CombinedOutput(); err != nil {
			t.Fatalf("go %v: %s %v", args, out, err)
		}
	}
	run("tool", "wire", "gen", "-generate_command=go tool wire", "./cmd/service")
	run("test", "./...")
	original, err := os.ReadFile("cmd/service/wire.go")
	must(t, err)
	if !strings.Contains(string(original), ".Catalog)") {
		t.Fatal("generated injector lost error catalog")
	}
	report := func(rule string) {
		t.Helper()
		issues, err := check.Scan(".")
		must(t, err)
		if rule == "" && len(issues) == 0 {
			return
		}
		for _, issue := range issues {
			if issue.Rule == rule {
				return
			}
		}
		t.Fatalf("expected %q, got %v", rule, issues)
	}
	report("")
	path := "internal/payments/adapters/inbound/httpapi/quote.go"
	handler, err := os.ReadFile(path)
	must(t, err)
	edited := strings.Replace(string(handler), "\"context\"", "\"context\"\n\"github.com/techsavvyash/groot/runtimes/go/httpx\"", 1)
	edited = strings.Replace(edited, `huma.Error500InternalServerError("Internal error")`, `httpx.Public(ctx, err, inbound.ErrStoreUnavailable)`, 1)
	must(t, os.WriteFile(path, []byte(edited), 0644))
	report("GRT504")
	edited = strings.Replace(edited, `Path: "/v1/payments/quote"`, `Path: "/v1/payments/quote", Errors: []int{503}`, 1)
	must(t, os.WriteFile(path, []byte(edited), 0644))
	report("")
	catalog := "internal/payments/errors.go"
	defined, err := os.ReadFile(catalog)
	must(t, err)
	duplicate := strings.Replace(string(defined), `"payments.store_unavailable"`, `"payments.invalid_line"`, 1)
	must(t, os.WriteFile(catalog, []byte(duplicate), 0644))
	report("GRT501")
	report("GRT503")
}
