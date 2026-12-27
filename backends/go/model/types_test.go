package model

import (
	"go/token"
	"go/types"
	"slices"
	"strings"
	"testing"
)

func TestHumaBodyProjectsPayloadInsteadOfTransportWrapper(t *testing.T) {
	body := types.NewStruct([]*types.Var{types.NewField(token.NoPos, nil, "Value", types.Typ[types.String], false)}, []string{`json:"value"`})
	wrapper := types.NewStruct([]*types.Var{
		types.NewField(token.NoPos, nil, "Body", body, false),
		types.NewField(token.NoPos, nil, "Trace", types.Typ[types.String], false),
	}, []string{"", `header:"X-Trace"`})
	reader := reader{types: map[string]row{}}
	id := reader.describeType("shop", "wire", humaBodyType(types.NewPointer(wrapper)))
	fields, ok := reader.types[id]["fields"].([]row)
	if !ok || len(fields) != 1 || fields[0]["name"] != "value" {
		t.Fatalf("wire fields: %+v", reader.types[id])
	}
}

func TestHumaListFieldConstraints(t *testing.T) {
	item := types.Typ[types.Int64]
	body := types.NewStruct([]*types.Var{
		types.NewField(token.NoPos, nil, "Counts", types.NewSlice(item), false),
		types.NewField(token.NoPos, nil, "Fixed", types.NewPointer(types.NewArray(item, 10)), false),
		types.NewField(token.NoPos, nil, "Name", types.Typ[types.String], false),
	}, []string{`json:"counts" minItems:"1" maxItems:"120"`, `maxItems:"10"`, `minItems:"2" maxItems:"40"`})
	reader := reader{types: map[string]row{}}
	fields := reader.fields("invoices", "huma", body)
	counts := fields[0]["constraints"].(row)
	fixed := fields[1]["constraints"].(row)
	if counts["minLength"] != int64(1) || counts["maxLength"] != int64(120) ||
		fixed["maxLength"] != int64(10) || fields[2]["constraints"] != nil {
		t.Fatalf("incorrect projected list constraints: %+v", fields)
	}
}

func TestControlParametersAreExcludedFromDomainContracts(t *testing.T) {
	pkg := types.NewPackage("context", "context")
	contextType := types.NewNamed(types.NewTypeName(token.NoPos, pkg, "Context", nil), types.NewInterfaceType(nil, nil), nil)
	tuple := types.NewTuple(types.NewVar(token.NoPos, nil, "ctx", contextType),
		types.NewVar(token.NoPos, nil, "err", types.Universe.Lookup("error").Type()),
		types.NewVar(token.NoPos, nil, "value", types.Typ[types.String]))
	reader := reader{types: map[string]row{}}
	got := reader.tupleTypes("shop", "domain", tuple)
	if !slices.Equal(got, []string{"type:shop/domain/string"}) {
		t.Fatalf("contract types: %v", got)
	}
	for id := range reader.types {
		if strings.Contains(id, "Context") || strings.Contains(id, "error") {
			t.Fatalf("control type leaked: %s", id)
		}
	}
}

func TestHumaNumericBoundsPreserveDeclaredDecimals(t *testing.T) {
	body := types.NewStruct([]*types.Var{
		types.NewField(token.NoPos, nil, "Amount", types.Typ[types.Float64], false),
		types.NewField(token.NoPos, nil, "Huge", types.Typ[types.Uint64], false),
		types.NewField(token.NoPos, nil, "Bad", types.Typ[types.Float64], false),
	}, []string{
		`minimum:"-0.10000000000000001" maximum:"1.25e2"`,
		`minimum:"-9223372036854775808" maximum:"18446744073709551615"`,
		`minimum:"NaN" maximum:"not-a-number"`,
	})
	r := reader{types: map[string]row{}}
	fields := r.fields("shop", "huma", body)
	// These represent source declarations; Huma's runtime float64 can round them.
	if got := fields[0]["constraints"].(row); got["min"] != "-0.10000000000000001" || got["max"] != "1.25e2" {
		t.Fatalf("decimal constraints lost: %#v", got)
	}
	if got := fields[1]["constraints"].(row); got["min"] != int64(-9223372036854775808) || got["max"] != "18446744073709551615" {
		t.Fatalf("wide integer constraints lost: %#v", got)
	}
	if fields[2]["constraints"] != nil {
		t.Fatalf("malformed constraints projected: %#v", fields[2])
	}
}
