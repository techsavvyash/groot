package fault_test

import (
	"errors"
	"fmt"
	"strings"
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

type loopingError struct{}

func (loopingError) Error() string   { return "private looping error" }
func (e loopingError) Unwrap() error { return e }

type panickingMatch struct{}

func (panickingMatch) Error() string { return "private driver error" }
func (panickingMatch) Is(error) bool { panic("private panic") }

func TestUnsafeFaultsAreRedacted(t *testing.T) {
	sentinel := errors.New("sentinel")
	for _, invalid := range []fault.Definition{
		fault.Define(sentinel, "private code", fault.Invalid, "Message"),
		fault.Define(sentinel, "test.sentinel", fault.Invalid, "Message with\nprivate line"),
	} {
		if _, err := fault.New(fault.Catalog{invalid}); err == nil || strings.Contains(err.Error(), "private") {
			t.Fatalf("unbounded catalog error: %v", err)
		}
	}
	valid, err := fault.New(fault.Catalog{fault.Define(sentinel, "test.sentinel", fault.Invalid, "Message")})
	if err != nil {
		t.Fatal(err)
	}
	for _, err := range []error{loopingError{}, panickingMatch{}} {
		if got := fault.Resolve(valid.WithContext(t.Context()), err, sentinel); got.Code != "groot.internal" {
			t.Fatalf("unexpected public error: %+v", got)
		}
	}
}
