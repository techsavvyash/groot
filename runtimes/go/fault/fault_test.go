package fault_test

import (
	"errors"
	"fmt"
	"testing"

	"github.com/techsavvyash/groot/runtimes/go/fault"
)

func TestCatalog(t *testing.T) {
	a, b := errors.New("a"), errors.New("b")
	first := fault.Define(a, "test.first", fault.Invalid, "First")
	second := fault.Define(b, "test.second", fault.Invalid, "Second")
	for _, bad := range []fault.Definition{fault.Define(a, "test.other", fault.Invalid, "Other"), fault.Define(b, "test.first", fault.Invalid, "Other"), fault.Define(b, "groot.internal", fault.Invalid, "Other")} {
		if _, err := fault.New(fault.Catalog{first}, fault.Catalog{bad}); err == nil {
			t.Fatal("expected invalid catalog")
		}
	}
	r, err := fault.New(fault.Catalog{first, second})
	if err != nil {
		t.Fatal(err)
	}
	ctx := r.WithContext(t.Context())
	wrapped := fmt.Errorf("cause: %w", errors.Join(b, a))
	if got := fault.Resolve(ctx, wrapped, a, b); got.Code != "test.second" {
		t.Error(got)
	}
	if got := fault.Resolve(ctx, wrapped, a); got.Code != "groot.internal" {
		t.Error(got)
	}
	if got := fault.Resolve(t.Context(), wrapped, a, b); got.Code != "groot.internal" {
		t.Error(got)
	}
}
