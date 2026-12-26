package scaffold

import (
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
		{"adapter", "payments/postgres", "outbound", "--family", "repository"},
		{"http", "payments/compare", "--uses", "Quote,Preview"},
	} {
		if err := GenerateAt(".", step[0], step[1], step[2:]...); err != nil {
			t.Fatalf("generate %v: %v", step, err)
		}
	}
	modules, err := declarations.Read(".")
	must(t, err)
	if len(modules) != 1 || len(modules[0].Providers) != 1 || len(modules[0].Providers[0].Ports) != 2 {
		t.Fatalf("port binding duplicated the service: %+v", modules)
	}
	families := modules[0].Families
	if len(families) != 1 || len(families[0].Candidates) != 2 || len(families[0].Ports) != 2 {
		t.Fatalf("incorrect generated family: %+v", families)
	}
	definitions, err := declarations.ReadConfig(".")
	must(t, err)
	if len(definitions) != 1 || definitions[0].Key != "payments.repository.provider" ||
		definitions[0].Default != "memory" || strings.Join(definitions[0].Values, ",") != "memory,postgres" {
		t.Fatalf("incorrect generated selector: %+v", definitions)
	}
	for name, want := range map[string]string{"memory": "map[string]string", "postgres": "is not implemented"} {
		data, err := os.ReadFile(filepath.Join("internal/payments/adapters/outbound", name, name+".go"))
		must(t, err)
		if !strings.Contains(string(data), want) {
			t.Errorf("%s implementation should contain %q", name, want)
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
