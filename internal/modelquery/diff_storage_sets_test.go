package modelquery

import (
	"slices"
	"strings"
	"testing"
)

func storageSetModel() Record {
	indexes := []any{
		Record{"name": "a", "fields": []any{"tenant", "id"}, "unique": true},
		Record{"name": "b", "fields": []any{"status"}, "unique": false},
	}
	implementation := Record{"providerId": "provider:shop/db", "indexes": indexes}
	storage := Record{
		"id": "storage:shop/orders", "key": []any{"tenant", "id"},
		"scope": []any{"workspace", "actor"}, "guarantees": []any{"atomic", "unique"},
		"atomicWith":   []any{"event:shop/changed", "storage:shop/outbox"},
		"recordTypeId": "type:shop/Union", "implementations": []any{implementation},
	}
	field := Record{"name": "amount", "typeId": "type:shop/Amount", "optional": false, "nullable": false}
	return Record{
		"storage": []any{storage},
		"types": []any{
			Record{"id": "type:shop/Union", "kind": "union", "memberTypeIds": []any{"type:shop/Enum", "type:shop/Record"}},
			Record{"id": "type:shop/Enum", "kind": "enum", "values": []any{"1", int64(1), nil}},
			Record{"id": "type:shop/Record", "kind": "record", "fields": []any{field}},
			Record{"id": "type:shop/Amount", "kind": "scalar", "representation": "int"},
		},
	}
}

func reverseStorageSets(model Record) {
	storage := Rows(model, "storage")[0]
	for _, key := range []string{"guarantees", "atomicWith"} {
		slices.Reverse(storage[key].([]any))
	}
	implementation := Rows(storage, "implementations")[0]
	slices.Reverse(implementation["indexes"].([]any))
	for _, item := range Rows(model, "types") {
		if item["kind"] == "union" {
			slices.Reverse(item["memberTypeIds"].([]any))
		}
		if item["kind"] == "enum" {
			slices.Reverse(item["values"].([]any))
		}
	}
}

func TestStorageSetReordering(t *testing.T) {
	before, after := storageSetModel(), storageSetModel()
	reverseStorageSets(after)
	if diff := Compare(before, after); len(diff.Changes) != 0 {
		t.Fatalf("reordering storage sets changed compatibility: %+v", diff)
	}
}

func TestStorageSetChangesAndOrderedDeclarations(t *testing.T) {
	tests := []struct {
		name   string
		mutate func(Record)
		want   string
	}{
		{"removed guarantee", func(m Record) { Rows(m, "storage")[0]["guarantees"] = []any{"atomic"} }, "changed guarantees"},
		{"removed atomic reference", func(m Record) { Rows(m, "storage")[0]["atomicWith"] = []any{"event:shop/changed"} }, "changed atomicWith"},
		{"reordered index fields", func(m Record) {
			indexes := Rows(Rows(m, "storage")[0], "implementations")[0]["indexes"].([]any)
			slices.Reverse(indexes[1].(Record)["fields"].([]any))
		}, "indexes"},
		{"changed duplicate index name", func(m Record) {
			impl := Rows(Rows(m, "storage")[0], "implementations")[0]
			indexes := impl["indexes"].([]any)
			indexes[0].(Record)["name"] = "a"
		}, "indexes"},
		{"reordered composite key", func(m Record) { slices.Reverse(Rows(m, "storage")[0]["key"].([]any)) }, "changed key"},
		{"reordered scope", func(m Record) { slices.Reverse(Rows(m, "storage")[0]["scope"].([]any)) }, "changed scope"},
		{"removed enum null", func(m Record) { Rows(m, "types")[1]["values"] = []any{"1", int64(1)} }, "type:shop/Enum values"},
		{"changed nested union member", func(m Record) { Rows(m, "types")[3]["representation"] = "string" }, "type:shop/Amount representation"},
		{"removed union member", func(m Record) { Rows(m, "types")[0]["memberTypeIds"] = []any{"type:shop/Enum"} }, "memberTypeIds"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			before, after := storageSetModel(), storageSetModel()
			reverseStorageSets(after)
			tc.mutate(after)
			diff := Compare(before, after)
			if !slices.ContainsFunc(diff.Changes, func(change Difference) bool { return change.Breaking && strings.Contains(change.Change, tc.want) }) {
				t.Fatalf("missing breaking %q: %+v", tc.want, diff)
			}
		})
	}
}

func TestStoredMemberSemantics(t *testing.T) {
	for _, kind := range []string{"union", "intersection", "discriminatedUnion"} {
		t.Run(kind, func(t *testing.T) {
			before, after := storageSetModel(), storageSetModel()
			Rows(before, "types")[0]["kind"] = kind
			Rows(after, "types")[0]["kind"] = kind
			slices.Reverse(Rows(after, "types")[0]["memberTypeIds"].([]any))
			if diff := Compare(before, after); len(diff.Changes) != 0 {
				t.Fatalf("unordered %s changed: %+v", kind, diff)
			}
			Rows(after, "types")[3]["representation"] = "string"
			if diff := Compare(before, after); !diff.Breaking || !slices.ContainsFunc(diff.Changes, func(c Difference) bool { return strings.Contains(c.Change, "type:shop/Amount representation") }) {
				t.Fatalf("%s member change missed: %+v", kind, diff)
			}
		})
	}
	for _, kind := range []string{"tuple", "generic"} {
		t.Run(kind, func(t *testing.T) {
			before, after := storageSetModel(), storageSetModel()
			for _, m := range []Record{before, after} {
				item := Rows(m, "types")[0]
				item["kind"] = kind
				if kind == "generic" {
					item["argumentTypeIds"] = item["memberTypeIds"]
					delete(item, "memberTypeIds")
				}
			}
			key := "memberTypeIds"
			if kind == "generic" {
				key = "argumentTypeIds"
			}
			slices.Reverse(Rows(after, "types")[0][key].([]any))
			if diff := Compare(before, after); !diff.Breaking {
				t.Fatalf("ordered %s reorder missed: %+v", kind, diff)
			}
		})
	}
}

func TestEmptyAtomicReferencesEqualOmission(t *testing.T) {
	before, after := storageSetModel(), storageSetModel()
	Rows(before, "storage")[0]["atomicWith"] = []any{}
	delete(Rows(after, "storage")[0], "atomicWith")
	if diff := Compare(before, after); len(diff.Changes) != 0 {
		t.Fatalf("empty and omitted sets differ: %+v", diff)
	}
}
