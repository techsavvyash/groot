package feature

import (
	fault "github.com/techsavvyash/groot/runtimes/go/fault"
	"testing"
)

func TestInvalidLineCatalogEntry(t *testing.T) {
	registry, err := fault.New(Catalog)
	if err != nil {
		t.Fatal(err)
	}
	declaration, found := registry.Lookup("invoices.invalid_line")
	if !found || declaration.Kind != fault.Invalid || declaration.Message != "Invalid quantity or unit price" {
		t.Fatalf("unexpected catalog declaration: %+v", declaration)
	}
}
