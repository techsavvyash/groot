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
