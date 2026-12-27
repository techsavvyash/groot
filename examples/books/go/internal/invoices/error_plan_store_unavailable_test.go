package feature

import (
	fault "github.com/techsavvyash/groot/runtimes/go/fault"
	"testing"
)

func TestPlanStoreUnavailableCatalogEntry(t *testing.T) {
	registry, err := fault.New(Catalog)
	if err != nil {
		t.Fatal(err)
	}
	declaration, found := registry.Lookup("invoices.plan_store_unavailable")
	if !found || declaration.Kind != fault.Unavailable || declaration.Message != "Payment plans temporarily unavailable" {
		t.Fatalf("unexpected catalog declaration: %+v", declaration)
	}
}
