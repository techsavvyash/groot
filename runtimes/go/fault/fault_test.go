package fault_test

import (
	"errors"
	"fmt"
	"math"
	"reflect"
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

type detailText string

func (detailText) MarshalJSON() ([]byte, error) { panic("untrusted custom marshaler") }

func TestPublicDetailsUseTheAllowedCatalogAndMatchedErrorBranch(t *testing.T) {
	cause := errors.New("private cause")
	other := errors.New("private other cause")
	schema := fault.Details{"limit": "integer", "estimate": "number", "label": "string", "fixed": "boolean"}
	definition := fault.Define(cause, "test.limit", fault.PreconditionFailed, "Limit exceeded", schema)
	// Registry definitions and resolution results are isolated snapshots.
	schema["limit"] = "string"
	r, err := fault.New(fault.Catalog{definition, fault.Define(other, "test.other", fault.Conflict, "Already exists")})
	if err != nil {
		t.Fatal(err)
	}
	definition.Details["fixed"] = "number"
	snapshot, _ := r.Lookup("test.limit")
	snapshot.Details["label"] = "number"
	ctx := r.WithContext(t.Context())
	values := map[string]any{"limit": 25, "estimate": 13.25, "label": detailText("public"), "fixed": true}
	detailed := fault.WithDetails(cause, values)
	values["label"] = "private mutation"
	result := fault.Resolve(ctx, fmt.Errorf("private wrapper: %w", detailed), cause)
	want := map[string]any{"limit": int64(25), "estimate": 13.25, "label": "public", "fixed": true}
	if result.Code != "test.limit" || !reflect.DeepEqual(result.PublicDetails(), want) {
		t.Fatalf("unexpected details: %s %+v", result.Code, result.PublicDetails())
	}
	result.PublicDetails()["label"] = "private mutation"
	if !reflect.DeepEqual(result.PublicDetails(), want) {
		t.Fatalf("public detail snapshot is mutable: %+v", result.PublicDetails())
	}
	for _, invalid := range []map[string]any{
		nil,
		{},
		{"limit": 23},
		{"limit": 25, "estimate": math.Inf(1), "label": "public", "fixed": true},
		{"limit": 1 << 53, "estimate": 0, "label": "public", "fixed": true},
		{"limit": 25, "estimate": 0, "label": "control\ntext", "fixed": true},
		{"limit": 25, "estimate": 0, "label": "public", "fixed": true, "secret": "private"},
	} {
		if got := fault.Resolve(ctx, fault.WithDetails(cause, invalid), cause); got.Code != "groot.internal" || len(got.PublicDetails()) != 0 {
			t.Errorf("invalid details escaped the boundary: %+v", got)
		}
	}
	if got := fault.Resolve(ctx, errors.Join(other, detailed), other); got.Code != "test.other" || len(got.PublicDetails()) != 0 {
		t.Errorf("details crossed error branches: %+v", got)
	}
	if got := fault.Resolve(ctx, errors.Join(detailed, other), other); got.Code != "groot.internal" || len(got.PublicDetails()) != 0 {
		t.Errorf("disallowed details crossed the boundary: %+v", got)
	}
}
