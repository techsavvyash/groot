package scaffold

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	check "github.com/techsavvyash/groot/backends/go/analysis"
	"github.com/techsavvyash/groot/backends/go/contracts"
	"github.com/techsavvyash/groot/backends/go/declarations"
	"github.com/techsavvyash/groot/backends/go/model"
)

func TestExplicitBootstrapOwnsNativeRoutes(t *testing.T) {
	if testing.Short() {
		t.Skip("builds contract export from a new native project")
	}
	framework, err := filepath.Abs("../../..")
	must(t, err)
	t.Chdir(t.TempDir())
	t.Setenv("GOWORK", "off")
	must(t, New("shipping", "", framework))
	t.Chdir("shipping")
	must(t, GenerateAt(".", "service", "payments/quote"))
	must(t, GenerateAt(".", "http", "payments/quote"))
	app, err := declarations.ReadApplication(".")
	must(t, err)
	if !app.Explicit || app.Name != "shipping" || len(app.ModulePaths) != 1 || len(app.Hosts) != 2 {
		t.Fatalf("invalid starter declarations: %+v", app)
	}
	feature := "internal/payments/"
	adapter := feature + "adapters/inbound/httpapi/"
	route, err := os.ReadFile(adapter + "quote.go")
	must(t, err)
	draft := strings.NewReplacer("QuoteInput", "DraftInput", "QuoteOutput", "DraftOutput", "RegisterQuote", "RegisterDraft", "payments_quote", "payments_draft", "/payments/quote", "/payments/draft").Replace(string(route))
	must(t, os.WriteFile(adapter+"draft.go", []byte(draft), 0644))
	if issues, err := check.Scan("."); err != nil || len(issues) != 1 || issues[0].Rule != "GRT304" {
		t.Fatalf("unlisted registration did not fail the check: %v %v", issues, err)
	}
	native, err := model.Inspect(".")
	must(t, err)
	data, _ := json.Marshal(native["routes"])
	if !strings.Contains(string(data), "route:payments/quote") || strings.Contains(string(data), "route:payments/draft") {
		t.Fatalf("IR exposed an unlisted native route: %s", data)
	}
	api, _, err := contracts.Export(".")
	must(t, err)
	if !strings.Contains(string(api), "/v1/payments/quote") || strings.Contains(string(api), "/v1/payments/draft") {
		t.Fatalf("contracts exposed an unlisted native route: %s", api)
	}
	file := feature + "module.go"
	original, err := os.ReadFile(file)
	must(t, err)
	explicit := strings.Replace(string(original), ".RegisterQuote)", ".RegisterQuote, nativeHTTP.RegisterDraft)", 1)
	if explicit == string(original) {
		t.Fatalf("could not locate module registration in %s", original)
	}
	must(t, os.WriteFile(file, []byte(explicit), 0644))
	if issues, err := check.Scan("."); err != nil || len(issues) != 0 {
		t.Fatalf("handwritten registration rejected: %v %v", issues, err)
	}
	api, _, err = contracts.Export(".")
	must(t, err)
	if !strings.Contains(string(api), "/v1/payments/draft") {
		t.Fatal("declared handwritten route missing from native export")
	}
	duplicate := strings.Replace(explicit, "nativeHTTP.RegisterDraft)", "nativeHTTP.RegisterDraft,nativeHTTP.RegisterDraft)", 1)
	must(t, os.WriteFile(file, []byte(duplicate), 0644))
	if _, err := declarations.Read("."); err == nil || !strings.Contains(err.Error(), "duplicate registration") {
		t.Fatalf("duplicate declaration accepted: %v", err)
	}
	missing := strings.Replace(explicit, "nativeHTTP.RegisterDraft", "nativeHTTP.RegisterMissing", 1)
	must(t, os.WriteFile(file, []byte(missing), 0644))
	if _, err := declarations.Read("."); err == nil {
		t.Fatal("missing handler declaration accepted")
	}
	must(t, os.WriteFile(file, []byte(explicit), 0644))
	must(t, os.Remove("internal/bootstrap/application.go"))
	must(t, os.Remove("internal/bootstrap/transports.go"))
	if _, err := declarations.Read("."); err == nil || !strings.Contains(err.Error(), "explicit Go application requires") {
		t.Fatalf("deleted bootstrap fell back to legacy discovery: %v", err)
	}
}
