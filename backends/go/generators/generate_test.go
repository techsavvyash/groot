package scaffold

import (
	"bytes"
	"go/format"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/techsavvyash/groot/backends/go/declarations"
)

func TestGenerateFamilyAndPortBinding(t *testing.T) {
	if testing.Short() {
		t.Skip("builds a generated Go application")
	}
	root, err := filepath.Abs("../../..")
	must(t, err)
	t.Chdir(t.TempDir())
	t.Setenv("GOWORK", "off")
	must(t, New("shipping", "", root))
	t.Chdir("shipping")
	for _, step := range [][]string{
		{"module", "payments", "--layout", "compact"},
		{"service", "payments/quote"},
		{"port", "payments/preview", "inbound", "--implementation", "Quote"},
		{"port", "payments/payment-store", "outbound"},
		{"port", "payments/refund-store", "outbound"},
		{"adapter", "payments/memory", "outbound", "--family", "repository", "--implements", "PaymentStore,RefundStore", "--default"},
		{"adapter", "payments/postgres", "outbound", "--family", "repository", "--driver", "postgres"},
		{"port", "payments/cache-store", "outbound"},
		{"adapter", "payments/cache", "outbound", "--implements", "CacheStore", "--bind", "--driver", "postgres"},
		{"http", "payments/compare", "--uses", "Quote,Preview"},
	} {
		if err := GenerateAt(".", step[0], step[1], step[2:]...); err != nil {
			t.Fatalf("generate %v: %v", step, err)
		}
	}
	modules, err := declarations.Read(".")
	must(t, err)
	if len(modules) != 1 || len(modules[0].Providers) != 2 || len(modules[0].Providers[0].Ports) != 2 {
		t.Fatalf("port binding duplicated the service: %+v", modules)
	}
	if got := declarations.InboundOperation(modules[0], "Preview"); got != "operation:payments/quote" {
		t.Fatalf("explicitly embedded Preview resolved to %q", got)
	}
	compare, err := os.ReadFile("internal/payments/adapters/inbound/httpapi/compare.go")
	must(t, err)
	if !strings.Contains(string(compare), `"groot.dev/uses": []string{"operation:payments/quote"}`) {
		t.Fatalf("composed aliases did not authorize Quote exactly once: %s", compare)
	}
	families := modules[0].Families
	if len(families) != 1 || len(families[0].Candidates) != 2 || len(families[0].Ports) != 2 {
		t.Fatalf("incorrect generated family: %+v", families)
	}
	definitions, err := declarations.ReadConfig(".")
	must(t, err)
	if len(definitions) != 3 || definitions[0].Key != "payments.cache.dsn" || !definitions[0].Sensitive ||
		definitions[1].Key != "payments.postgres.dsn" || definitions[1].When == nil || definitions[1].When.Equals != "postgres" ||
		definitions[2].Key != "payments.repository.provider" || definitions[2].Default != "memory" ||
		strings.Join(definitions[2].Values, ",") != "memory,postgres" {
		t.Fatalf("incorrect generated selector or deployment keys: %+v", definitions)
	}
	for name, want := range map[string]string{"memory": "map[string]string", "postgres": "github.com/jackc/pgx/v5/stdlib", "cache": "github.com/jackc/pgx/v5/stdlib"} {
		data, err := os.ReadFile(filepath.Join("internal/payments/adapters/outbound", name, name+".go"))
		must(t, err)
		if !strings.Contains(string(data), want) {
			t.Errorf("%s implementation should contain %q", name, want)
		}
	}
	for _, path := range []string{"module.go", "family_repository.go", "config.go"} {
		path = filepath.Join("internal/payments", path)
		data, err := os.ReadFile(path)
		must(t, err)
		formatted, err := format.Source(data)
		must(t, err)
		if !bytes.Equal(formatted, data) {
			t.Errorf("generated updates left %s unformatted", path)
		}
	}
	for _, name := range []string{"postgres", "cache"} {
		data, err := os.ReadFile(filepath.Join("internal/payments/adapters/outbound", name, "001_payments_"+name+"_entries.sql"))
		must(t, err)
		if !strings.Contains(string(data), "CREATE TABLE payments_"+name+"_entries") {
			t.Fatal("missing service-owned PostgreSQL migration")
		}
	}

	must(t, Injector(".", true))
	must(t, Injector(".", false))
	for _, args := range [][]string{{"tool", "wire", "gen", "-generate_command=go tool wire", "./cmd/service"}, {"test", "./..."}} {
		if output, err := exec.CommandContext(t.Context(), "go", args...).CombinedOutput(); err != nil {
			t.Fatalf("go %v: %v\n%s", args, err, output)
		}
	}
}
