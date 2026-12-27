package scaffold

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/techsavvyash/groot/backends/go/contracts"
	"github.com/techsavvyash/groot/backends/go/declarations"
	"github.com/techsavvyash/groot/backends/go/model"
)

func TestGeneratedOperationOptions(t *testing.T) {
	if testing.Short() {
		t.Skip("compiles a generated Go graph and contract exporter")
	}
	framework, err := filepath.Abs("../../..")
	must(t, err)
	t.Chdir(t.TempDir())
	t.Setenv("GOWORK", "off")
	must(t, New("checkout", "", framework))
	t.Chdir("checkout")
	for _, step := range [][]string{
		{"port", "payments/payment-store", "outbound"},
		{"port", "payments/audit-store", "outbound"},
		{"adapter", "payments/memory", "outbound", "--implements", "PaymentStore", "--bind"},
		{"adapter", "payments/audit-memory", "outbound", "--implements", "AuditStore", "--bind"},
		{"service", "payments/create", "--requires", "PaymentStore,AuditStore"},
		{"http", "payments/create", "--method", "PUT", "--path", "/v1/payments", "--controller", "Payments", "--uses", "Create"},
		{"mcp", "payments/create", "--name", "create_payment", "--controller", "Payments"},
		{"http", "payments/lookup", "--uses", "Create", "--method", "GET", "--path", "/v1/payments/lookup"},
	} {
		if err := GenerateAt(".", step[0], step[1], step[2:]...); err != nil {
			t.Fatalf("generate %v: %v", step, err)
		}
	}
	for _, transport := range []struct{ kind, directory string }{{"http", "httpapi"}, {"mcp", "mcp"}} {
		dir := filepath.Join("internal/payments/adapters/inbound", transport.directory)
		canonical := filepath.Join(dir, "controller_payments.go")
		original, err := os.ReadFile(canonical)
		must(t, err)
		custom := filepath.Join(dir, "custom_controller.go")
		must(t, os.Remove(canonical))
		must(t, os.WriteFile(custom, []byte(strings.ReplaceAll(string(original), "port1", "processor")), 0644))
		must(t, os.WriteFile(filepath.Join(dir, "create.go"), []byte(strings.ReplaceAll(readGenerated(t, filepath.Join(dir, "create.go")), "c.port1", "c.processor")), 0644))
		must(t, GenerateAt(".", transport.kind, "payments/review", "--uses", "Create", "--controller", "Payments"))
		generated := readGenerated(t, filepath.Join(dir, "review.go"))
		if !strings.Contains(generated, "c.processor.Execute(") || strings.Contains(generated, "c.port1") {
			t.Fatalf("%s generator ignored the handwritten controller field: %s", transport.kind, generated)
		}
		updated := readGenerated(t, custom)
		ambiguous := strings.Replace(updated, "processor inbound.Create", "processor inbound.Create\n backup inbound.Create", 1)
		ambiguous = strings.Replace(ambiguous, "PaymentsController{processor}", "PaymentsController{processor: processor}", 1)
		must(t, os.WriteFile(custom, []byte(ambiguous), 0644))
		module := readGenerated(t, "internal/payments/module.go")
		err = GenerateAt(".", transport.kind, "payments/ambiguous", "--uses", "Create", "--controller", "Payments")
		if err == nil || !strings.Contains(err.Error(), "multiple fields for inbound port Create") {
			t.Fatalf("missing ambiguous controller diagnostic: %v", err)
		}
		if _, err := os.Stat(filepath.Join(dir, "ambiguous.go")); !os.IsNotExist(err) || readGenerated(t, "internal/payments/module.go") != module {
			t.Fatal("ambiguous reuse modified the project")
		}
		must(t, os.WriteFile(custom, []byte(updated), 0644))
	}
	for _, step := range [][]string{
		{"service", "payments/refuse", "--requires", "PaymentStore,PaymentStore"},
		{"service", "payments/refuse", "--requires", "Missing"},
		{"http", "payments/refuse", "--path", "/v1/{data}", "--uses", "Create"},
		{"http", "payments/refuse", "--method", "OPTIONS", "--uses", "Create"},
		{"mcp", "payments/refuse", "--name", "tool\nheader", "--uses", "Create"},
	} {
		if err := GenerateAt(".", step[0], step[1], step[2:]...); err == nil {
			t.Fatalf("accepted unsafe or unsupported option: %v", step)
		}
	}
	if _, err := os.Stat("internal/payments/app/refuse.go"); !os.IsNotExist(err) {
		t.Fatalf("failed generation modified the project: %v", err)
	}
	modules, err := declarations.Read(".")
	must(t, err)
	var ordered []string
	for _, provider := range modules[0].Providers {
		if provider.Constructor == "NewCreate" {
			for _, dependency := range provider.Dependencies {
				ordered = append(ordered, dependency.Name)
			}
		}
	}
	if strings.Join(ordered, ",") != "PaymentStore,AuditStore" {
		t.Fatalf("wire dependencies do not reflect the requested ports: %v", ordered)
	}
	must(t, Injector(".", true))
	for _, args := range [][]string{{"tool", "wire", "gen", "-generate_command=go tool wire", "./cmd/service"}, {"test", "./..."}} {
		if output, err := exec.CommandContext(t.Context(), "go", args...).CombinedOutput(); err != nil {
			t.Fatalf("go %v: %v\n%s", args, err, output)
		}
	}
	native, err := model.Inspect(".")
	must(t, err)
	projected, err := json.Marshal(native["tools"])
	must(t, err)
	if !strings.Contains(string(projected), `"operationId":"operation:payments/create"`) ||
		!strings.Contains(string(projected), `"value":"create_payment"`) {
		t.Fatalf("custom public name changed the canonical operation: %s", projected)
	}
	var graph struct {
		Routes []struct{ ID, InputTypeID string }
		Types  []struct {
			ID     string
			Fields []struct {
				Name     string
				Optional bool
			}
		}
	}
	data, err := json.Marshal(native)
	must(t, err)
	must(t, json.Unmarshal(data, &graph))
	var lookupType string
	for _, route := range graph.Routes {
		if route.ID == "route:payments/lookup" {
			lookupType = route.InputTypeID
		}
	}
	valueFound := false
	for _, shape := range graph.Types {
		if shape.ID != lookupType {
			continue
		}
		for _, field := range shape.Fields {
			valueFound = valueFound || field.Name == "value" && !field.Optional
		}
	}
	if !valueFound {
		t.Fatalf("required lookup query field missing from IR: %s", lookupType)
	}

	api, tools, err := contracts.Export(".")
	must(t, err)
	var spec struct {
		Paths map[string]map[string]struct {
			Parameters []struct{ Name, In string }
		}
	}
	must(t, json.Unmarshal(api, &spec))
	lookup := spec.Paths["/v1/payments/lookup"]["get"]
	if _, ok := spec.Paths["/v1/payments"]["put"]; !ok || len(lookup.Parameters) != 1 ||
		lookup.Parameters[0].Name != "value" || lookup.Parameters[0].In != "query" ||
		!strings.Contains(string(tools), `"name":"create_payment"`) {
		t.Fatalf("generated native contracts do not reflect transport flags: %s\n%s", api, tools)
	}
}

func readGenerated(t *testing.T, path string) string {
	t.Helper()
	content, err := os.ReadFile(path)
	must(t, err)
	return string(content)
}
