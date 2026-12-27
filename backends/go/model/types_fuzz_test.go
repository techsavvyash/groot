package model

import (
	"encoding/json"
	"fmt"
	"go/token"
	"go/types"
	"strconv"
	"strings"
	"testing"

	"github.com/techsavvyash/groot/internal/irjson"
)

func syntheticTypes(data []byte) []types.Type {
	pkgA := types.NewPackage("example.org/alpha", "same")
	pkgB := types.NewPackage("example.org/beta", "same")
	named := func(pkg *types.Package, name string, base types.Type) *types.Named {
		return types.NewNamed(types.NewTypeName(token.NoPos, pkg, name, nil), base, nil)
	}
	recursive := types.NewNamed(types.NewTypeName(token.NoPos, pkgA, "Node", nil), nil, nil)
	recursive.SetUnderlying(types.NewStruct([]*types.Var{types.NewField(token.NoPos, pkgA, "Next", types.NewPointer(recursive), false)}, []string{`json:"next,omitempty"`}))
	parameter := types.NewTypeParam(types.NewTypeName(token.NoPos, nil, "T", nil), types.NewInterfaceType(nil, nil).Complete())
	generic := types.NewNamed(types.NewTypeName(token.NoPos, pkgA, "Box", nil), types.NewSlice(parameter), nil)
	generic.SetTypeParams([]*types.TypeParam{parameter})
	instance, err := types.Instantiate(nil, generic, []types.Type{types.Typ[types.Int64]}, true)
	if err != nil {
		panic(err) // fixed, valid synthetic declaration
	}
	alias := types.NewAlias(types.NewTypeName(token.NoPos, pkgA, "Text", nil), types.Typ[types.String])
	all := []types.Type{types.Typ[types.Int64], types.Typ[types.String], types.Typ[types.Float64], named(pkgA, "Value", types.Typ[types.Int64]), named(pkgB, "Value", types.Typ[types.String]), recursive, alias, instance}
	for i, b := range data {
		if i >= 32 {
			break
		}
		child := all[int(b)%len(all)]
		switch b % 6 {
		case 0:
			all = append(all, types.NewPointer(child))
		case 1:
			all = append(all, types.NewSlice(child))
		case 2:
			all = append(all, types.NewArray(child, int64(b%17)))
		case 3:
			all = append(all, types.NewMap(types.Typ[types.String], child))
		case 4:
			all = append(all, types.NewStruct([]*types.Var{types.NewField(token.NoPos, nil, fmt.Sprintf("Field%d", i), child, false)}, []string{fmt.Sprintf(`json:"field%d,omitempty" minimum:"-%d"`, i, b)}))
		case 5:
			all = append(all, named(pkgA, fmt.Sprintf("Generated%d", i), child.Underlying()))
		}
	}
	return all
}

func projectionReader() *reader {
	return &reader{types: map[string]row{}, modules: map[string]row{}, incomplete: map[string]bool{}}
}

func FuzzProjectGoTypes(f *testing.F) {
	f.Add([]byte{})
	f.Add([]byte{0, 1, 2, 3, 4, 5, 6, 7, 8, 9})
	f.Fuzz(func(t *testing.T, data []byte) {
		all := syntheticTypes(data)
		forward, backward := projectionReader(), projectionReader()
		ids := make([]string, len(all))
		for i, typ := range all {
			ids[i] = forward.describeType("shop", "domain", typ)
		}
		for i := len(all) - 1; i >= 0; i-- {
			if id := backward.describeType("shop", "domain", all[i]); id != ids[i] {
				t.Fatalf("ID changed with order: %q / %q", ids[i], id)
			}
		}
		for i := range all {
			for j := 0; j < i; j++ {
				if ids[i] == ids[j] && !types.Identical(all[i], all[j]) {
					t.Fatalf("distinct Go types share %s: %v / %v", ids[i], all[i], all[j])
				}
			}
		}
		a, err := json.Marshal(forward.types)
		if err != nil {
			t.Fatal(err)
		}
		b, err := json.Marshal(backward.types)
		if err != nil {
			t.Fatal(err)
		}
		if string(a) != string(b) {
			t.Fatal("projection depends on traversal order")
		}
		var graph map[string]map[string]any
		if err := json.Unmarshal(a, &graph); err != nil {
			t.Fatal(err)
		}
		var check func(any)
		check = func(value any) {
			switch v := value.(type) {
			case map[string]any:
				for k, item := range v {
					if k == "typeId" || k == "baseTypeId" || k == "elementTypeId" || k == "keyTypeId" {
						if id, ok := item.(string); ok && graph[id] == nil {
							t.Fatalf("unresolved %s %s", k, id)
						}
					}
					if k == "argumentTypeIds" {
						for _, child := range item.([]any) {
							if id, ok := child.(string); ok && graph[id] == nil {
								t.Fatalf("unresolved generic argument %s", id)
							}
						}
					}
					check(item)
				}
			case []any:
				for _, item := range v {
					check(item)
				}
			}
		}
		for _, entry := range graph {
			check(entry)
		}
	})
}

func FuzzProjectGoConstraints(f *testing.F) {
	for _, s := range []string{"-9223372036854775808", "0.1", "9007199254740993.0", "18446744073709551615", "NaN", "1e100"} {
		f.Add(s)
	}
	f.Fuzz(func(t *testing.T, raw string) {
		if len(raw) > 128 || strings.ContainsAny(raw, "\x00\n\r") {
			return
		}
		tag := fmt.Sprintf("minimum:%s maximum:%s", strconv.Quote(raw), strconv.Quote(raw))
		body := types.NewStruct([]*types.Var{types.NewField(token.NoPos, nil, "Amount", types.Typ[types.Float64], false)}, []string{tag})
		r := projectionReader()
		fields := r.fields("shop", "huma", body)
		constraints, _ := fields[0]["constraints"].(row)
		if n, err := strconv.ParseInt(raw, 10, 64); err == nil {
			if constraints["min"] != n || constraints["max"] != n {
				t.Fatalf("integer %q lost: %#v", raw, constraints)
			}
			return
		}
		if _, ok := irjson.CompareNumbers(raw, raw); ok {
			if constraints["min"] != raw || constraints["max"] != raw {
				t.Fatalf("decimal %q lost: %#v", raw, constraints)
			}
		} else if constraints["min"] != nil || constraints["max"] != nil {
			t.Fatalf("invalid decimal %q projected", raw)
		}
	})
}
