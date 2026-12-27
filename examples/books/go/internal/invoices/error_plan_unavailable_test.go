package feature

import (
	fault "github.com/techsavvyash/groot/runtimes/go/fault"
	"testing"
)

func TestPlanUnavailableCatalogEntry(t *testing.T) {
	registry, err := fault.New(Catalog)
	if err != nil {
		t.Fatal(err)
	}
	declaration, found := registry.Lookup("invoices.plan_unavailable")
	if !found || declaration.Kind != fault.Invalid || declaration.Message != "Payment plan unavailable" {
		t.Fatalf("unexpected catalog declaration: %+v", declaration)
	}
}
