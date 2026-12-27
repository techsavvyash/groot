package scaffold

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	check "github.com/techsavvyash/groot/backends/go/analysis"
	"github.com/techsavvyash/groot/backends/go/contracts"
	gomodel "github.com/techsavvyash/groot/backends/go/model"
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
		{"error", "payments/missing", "--kind", "not_found"},
		{"error", "payments/duplicate", "--kind", "conflict"},
		{"error", "payments/discount-limit", "--detail", "limit:integer", "--kind", "precondition_failed"},
		{"http", "payments/quote"},
		{"mcp", "payments/quote"},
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
	edited = strings.Replace(edited, `huma.Error500InternalServerError("Internal error")`, `httpx.Public(ctx, err, inbound.ErrStoreUnavailable, inbound.ErrDiscountLimit)`, 1)
	must(t, os.WriteFile(path, []byte(edited), 0644))
	report("GRT504")
	edited = strings.Replace(edited, `Path: "/v1/payments/quote"`, `Path: "/v1/payments/quote", Errors: []int{503}`, 1)
	must(t, os.WriteFile(path, []byte(edited), 0644))
	report("GRT504")
	edited = strings.Replace(edited, "Errors: []int{503}", "Errors: []int{503,412}", 1)
	must(t, os.WriteFile(path, []byte(edited), 0644))
	report("")
	mcpPath := "internal/payments/adapters/inbound/mcp/quote.go"
	tool, err := os.ReadFile(mcpPath)
	must(t, err)
	declaredTool := strings.Replace(string(tool), "\"context\"", "\"context\"\n\"github.com/techsavvyash/groot/runtimes/go/mcpx\"", 1)
	declaredTool = strings.Replace(declaredTool, "return nil, QuoteOutput{}, err", "return mcpx.Public(ctx, err, inbound.ErrStoreUnavailable, inbound.ErrDiscountLimit), QuoteOutput{}, nil", 1)
	must(t, os.WriteFile(mcpPath, []byte(declaredTool), 0644))
	native, err := gomodel.Inspect(".")
	must(t, err)
	for _, section := range []string{"routes", "tools", "operations"} {
		data, err := json.Marshal(native[section])
		must(t, err)
		if !strings.Contains(string(data), "error:payments/store_unavailable") || !strings.Contains(string(data), "error:payments/discount_limit") {
			t.Errorf("%s dropped an explicitly allowed failure: %s", section, data)
		}
	}
	errors, err := json.Marshal(native["errors"])
	must(t, err)
	if !strings.Contains(string(errors), `"details":{"limit":"integer"}`) || !strings.Contains(string(errors), `"status":412`) {
		t.Fatalf("application model omitted catalog metadata: %s", errors)
	}
	api, tools, err := contracts.Export(".")
	must(t, err)
	if !strings.Contains(string(api), "x-groot-errors") || !strings.Contains(string(api), "payments.store_unavailable") ||
		!strings.Contains(string(tools), "groot.dev/errors") || !strings.Contains(string(tools), "payments.store_unavailable") ||
		!strings.Contains(string(api), `"details":{"limit":"integer"}`) || !strings.Contains(string(tools), `"details":{"limit":"integer"}`) ||
		!strings.Contains(string(api), `"status":412`) || !strings.Contains(string(tools), `"status":412`) {
		t.Fatalf("native contract omitted catalog metadata: %s %s", api, tools)
	}
	// Changing a provider or port can invalidate the previous Wire output.
	// The source-only fault projection must still allow repairing that output.
	stale, err := os.OpenFile("cmd/service/wire_gen.go", os.O_APPEND|os.O_WRONLY, 0)
	must(t, err)
	_, err = stale.WriteString("\nvar _ removedPort\n")
	must(t, err)
	must(t, stale.Close())
	must(t, Injector(".", true))
	run("tool", "wire", "gen", "-generate_command=go tool wire", "./cmd/service")
	run("test", "./...")

	catalog := "internal/payments/errors.go"
	defined, err := os.ReadFile(catalog)
	must(t, err)
	dynamic := strings.Replace(string(defined), `fault.Details{"limit": "integer"}`, "detailTypes()", 1)
	dynamic += `func detailTypes() fault.Details { return fault.Details{"limit": "integer"} }`
	must(t, os.WriteFile(catalog, []byte(dynamic), 0644))
	report("GRT501")
	duplicate := strings.Replace(string(defined), `"payments.store_unavailable"`, `"payments.invalid_line"`, 1)
	must(t, os.WriteFile(catalog, []byte(duplicate), 0644))
	report("GRT501")
	report("GRT503")
}

func TestParseErrorArgs(t *testing.T) {
	for _, args := range [][]string{
		{},
		{"--kind", "private"},
		{"--kind", "not_found", "--kind", "invalid"},
		{"--kind", "conflict", "--detail", "Limit:integer"},
		{"--kind", "conflict", "--detail", "limit:object"},
		{"--kind", "conflict", "--detail", "limit:integer", "--detail", "limit:integer"},
	} {
		if _, _, err := ParseErrorArgs(args); err == nil {
			t.Errorf("accepted invalid arguments: %v", args)
		}
	}
	kind, details, err := ParseErrorArgs([]string{"--detail", "limit:integer", "--kind", "precondition_failed", "--detail", "isActive:boolean"})
	if err != nil || kind != "precondition_failed" || details["limit"] != "integer" || details["isActive"] != "boolean" {
		t.Fatalf("unexpected parsed arguments: %s %v %v", kind, details, err)
	}
}
