package contracts_test

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/techsavvyash/groot/backends/go/contracts"
	scaffold "github.com/techsavvyash/groot/backends/go/generators"
)

func TestNativeExportWithGroupedPorts(t *testing.T) {
	if testing.Short() {
		t.Skip("compiles an isolated contract exporter")
	}
	framework, err := filepath.Abs("../../..")
	if err != nil {
		t.Fatal(err)
	}
	t.Chdir(t.TempDir())
	t.Setenv("GOWORK", "off")
	if err := scaffold.New("shipping", "", framework); err != nil {
		t.Fatal(err)
	}
	root, err := filepath.Abs("shipping")
	if err != nil {
		t.Fatal(err)
	}
	for _, spec := range [][]string{
		{"service", "payments/quote"},
		{"service", "payments/tax"},
		{"http", "payments/quote"},
		{"http", "payments/compare", "--uses", "Quote,Tax", "--controller", "Pricing"},
		{"mcp", "payments/compare", "--uses", "Quote,Tax", "--controller", "Pricing"},
	} {
		if err := scaffold.GenerateAt(root, spec[0], spec[1], spec[2:]...); err != nil {
			t.Fatal(err)
		}
	}
	// Constructors panic if the export path attempts to build the graph.
	app := filepath.Join(root, "internal/payments/app/quote.go")
	data, err := os.ReadFile(app)
	if err != nil {
		t.Fatal(err)
	}
	data = []byte(strings.Replace(string(data), "return &Quote{}", `panic("native export must not acquire application providers")`, 1))
	if err := os.WriteFile(app, data, 0644); err != nil {
		t.Fatal(err)
	}
	if _, err := contracts.HeimdallOperations(root); err == nil || !strings.Contains(err.Error(), "does not declare a Heimdall access policy") {
		t.Fatalf("permission preflight accepted an application without a Heimdall declaration: %v", err)
	}
	operations, err := contracts.AccessOperations(root)
	if err != nil || !slices.Equal(operations, []string{"operation:payments/compare", "operation:payments/quote", "operation:payments/tax"}) {
		t.Fatalf("unexpected native access operations: %v, %v", operations, err)
	}
	openapi, tools, err := contracts.Export(root)
	if err != nil {
		t.Fatal(err)
	}
	var http struct {
		OpenAPI string
		Paths   map[string]json.RawMessage
	}
	if err := json.Unmarshal(openapi, &http); err != nil || http.OpenAPI != "3.1.1" || len(http.Paths) != 2 || http.Paths["/v1/payments/compare"] == nil {
		t.Fatalf("native OpenAPI missing grouped route: %s %v", openapi, err)
	}
	var mcp struct {
		Tools []struct {
			Name         string
			InputSchema  map[string]any
			OutputSchema map[string]any
		}
	}
	if err := json.Unmarshal(tools, &mcp); err != nil || len(mcp.Tools) != 1 || mcp.Tools[0].Name != "payments_compare" || mcp.Tools[0].InputSchema == nil || mcp.Tools[0].OutputSchema == nil {
		t.Fatalf("native MCP discovery missing tool schema: %s %v", tools, err)
	}
	entries, err := os.ReadDir(root)
	if err != nil {
		t.Fatal(err)
	}
	for _, entry := range entries {
		if strings.Contains(entry.Name(), "groot_contract_") {
			t.Fatalf("export changed project workspace: %s", entry.Name())
		}
	}
	file := filepath.Join(root, "internal/payments/adapters/inbound/httpapi/compare.go")
	source, err := os.ReadFile(file)
	if err != nil {
		t.Fatal(err)
	}
	for _, test := range []struct{ old, new, want string }{
		{`OperationID: "payments_compare"`, `OperationID: "payments_quote"`, "duplicate HTTP operation ID"},
		{`Path: "/v1/payments/compare"`, `Path: path()`, "requires literals or declared non-sensitive startup keys"},
	} {
		edited := strings.Replace(string(source), test.old, test.new, 1) + "\nfunc path() string { return \"/dynamic\" }\n"
		if err := os.WriteFile(file, []byte(edited), 0644); err != nil {
			t.Fatal(err)
		}
		if _, _, err := contracts.Export(root); err == nil || !strings.Contains(err.Error(), test.want) {
			t.Fatalf("expected %q, got %v", test.want, err)
		}
		if _, err := contracts.AccessOperations(root); err == nil || !strings.Contains(err.Error(), test.want) {
			t.Fatalf("expected native access operation recovery to reject %q, got %v", test.want, err)
		}
	}
	if err := os.WriteFile(file, append(source, []byte("\nfunc init() { panic(\"private initializer\") }\n")...), 0644); err != nil {
		t.Fatal(err)
	}
	if _, _, err := contracts.Export(root); err == nil || !strings.Contains(err.Error(), "custom initializer") || strings.Contains(err.Error(), "private initializer") {
		t.Fatalf("initializer was not rejected safely: %v", err)
	}
}

func TestPublicSymbolicRouteExport(t *testing.T) {
	if testing.Short() {
		t.Skip("compiles an isolated contract exporter")
	}
	framework, err := filepath.Abs("../../..")
	if err != nil {
		t.Fatal(err)
	}
	t.Chdir(t.TempDir())
	t.Setenv("GOWORK", "off")
	if err := scaffold.New("shipping", "", framework); err != nil {
		t.Fatal(err)
	}
	root, err := filepath.Abs("shipping")
	if err != nil {
		t.Fatal(err)
	}
	for _, kind := range []string{"service", "http", "mcp"} {
		if err := scaffold.GenerateAt(root, kind, "payments/quote"); err != nil {
			t.Fatal(err)
		}
	}
	if err := scaffold.GenerateAt(root, "error", "payments/invalid-order", "--kind", "invalid"); err != nil {
		t.Fatal(err)
	}

	write := func(file, value string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(root, file), []byte(value), 0644); err != nil {
			t.Fatal(err)
		}
	}
	httpPath := "internal/payments/adapters/inbound/httpapi/quote.go"
	source, err := os.ReadFile(filepath.Join(root, httpPath))
	if err != nil {
		t.Fatal(err)
	}
	route := strings.Replace(string(source), `"context"`, `"context"`+"\n"+`"github.com/techsavvyash/groot/runtimes/go/config"`, 1)
	route = strings.Replace(route, "service inbound.Quote)", "service inbound.Quote, settings config.Snapshot)", 1)
	route = strings.Replace(route, `Path: "/v1/payments/quote"`, `Path: Prefix.Get(settings)+"/payments/quote"`, 1)
	route += "\nvar Prefix=config.String(\"prefix\", config.Default(\"/v1\"))\n"
	write(httpPath, route)
	mcpPath := "internal/payments/adapters/inbound/mcp/quote.go"
	source, err = os.ReadFile(filepath.Join(root, mcpPath))
	if err != nil {
		t.Fatal(err)
	}
	tool := strings.Replace(string(source), `"context"`, `"context"`+"\n"+`"github.com/techsavvyash/groot/runtimes/go/config"`, 1)
	tool = strings.Replace(tool, "service inbound.Quote)", "service inbound.Quote, settings config.Snapshot)", 1)
	tool = strings.Replace(tool, `Name: "payments_quote"`, `Name: ToolName.Get(settings)`, 1)
	tool += "\nvar ToolName=config.String(\"tool_name\", config.Default(\"payments_quote\"))\n"
	tool = strings.Replace(tool, `"context"`, `"context"`+"\n"+`"github.com/techsavvyash/groot/runtimes/go/mcpx"`, 1)
	tool = strings.Replace(tool, `return nil, QuoteOutput{}, err`, `return mcpx.Public(ctx,err,inbound.ErrInvalidOrder),QuoteOutput{},nil`, 1)

	write(mcpPath, tool)
	write("internal/payments/config.go", `package feature
import (
  "example.com/shipping/internal/payments/adapters/inbound/httpapi"
  mch "example.com/shipping/internal/payments/adapters/inbound/mcp"
  "github.com/techsavvyash/groot/runtimes/go/config"
)
var Secret=config.Secret("credential",config.Required())
var Config=config.Group("payments",httpapi.Prefix,mch.ToolName,Secret)
`)
	compiler := exec.CommandContext(t.Context(), "go", "test", "./internal/bootstrap")
	compiler.Dir = root
	if data, err := compiler.CombinedOutput(); err != nil {
		t.Fatalf("compile symbolic declarations: %v\n%s", err, data)
	}
	if err := os.MkdirAll(filepath.Join(root, "config"), 0755); err != nil {
		t.Fatal(err)
	}
	write("config/test.yaml", "payments: {prefix: /yaml, tool_name: yaml_quote}\n")
	t.Setenv("GROOT_PAYMENTS__PREFIX", "/override")
	for _, sample := range []struct{ env, path, tool string }{
		{"", "/v1/payments/quote", "payments_quote"},
		{"test", "/override/payments/quote", "yaml_quote"},
	} {
		api, tools, err := contracts.ExportForEnvironment(root, sample.env)
		if err != nil || !strings.Contains(string(api), sample.path) || !strings.Contains(string(tools), sample.tool) || !strings.Contains(string(tools), "payments.invalid_order") {
			t.Fatalf("symbolic export for %q failed: %v\n%s\n%s", sample.env, err, api, tools)
		}
	}
	t.Setenv("GROOT_HTTP_ENABLED", "false")
	t.Setenv("GROOT_PAYMENTS__PREFIX", "/mcp")
	api, tools, err := contracts.ExportForEnvironment(root, "test")
	if err != nil || !strings.Contains(string(api), `"paths":{}`) || !strings.Contains(string(tools), "yaml_quote") {
		t.Fatalf("disabled HTTP branch leaked into deployment contracts: %s %s %v", api, tools, err)
	}
	t.Setenv("GROOT_HTTP_ENABLED", "true")
	if _, _, err := contracts.ExportForEnvironment(root, "test"); err == nil || !strings.Contains(err.Error(), "reserved management path") {
		t.Fatalf("startup reserved path accepted: %v", err)
	}

	write(httpPath, strings.Replace(route, "Prefix.Get(settings)", "Prefix.Get(alternate(settings))", 1)+
		"\nfunc alternate(config.Snapshot) config.Snapshot { panic(\"must not execute\") }\n")
	if _, _, err := contracts.Export(root); err == nil || !strings.Contains(err.Error(), "snapshot parameter") {
		t.Fatalf("unsafe accessor was accepted: %v", err)
	}
}
