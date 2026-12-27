package modelquery

import (
	"fmt"
	"os"
	"reflect"
	"slices"
	"testing"
)

// Exercise strict HTTP and MCP request records. Compare the diff's decision
// to a small exhaustive language of old clients, independently of the graph
// traversal. An absent field accepts omission only. Explicit null is distinct.
func FuzzRequestCompatibility(f *testing.F) {
	for _, seed := range [][3]byte{
		{0, 0, 0}, {1, 0, 1}, {3, 0, 0}, {0, 3, 1},
		{7, 1, 2}, {1, 7, 3}, {31, 15, 2}, {17, 9, 0},
	} {
		f.Add(seed[0], seed[1], seed[2])
	}
	f.Fuzz(func(t *testing.T, old, next, profile byte) {
		const omitted, null = -4, -3
		accepts := func(bits byte, value int) bool {
			switch {
			case bits&1 == 0:
				return value == omitted
			case value == omitted:
				return bits&2 != 0
			case value == null:
				return bits&4 != 0
			default:
				return value >= -2+int((bits>>3)&3) && value <= 4-int((bits>>5)&3)
			}
		}
		build := func(bits byte) Record {
			fields := []any{}
			if bits&1 != 0 {
				fields = append(fields, Record{"name": "quantity", "optional": bits&2 != 0,
					"nullable": bits&4 != 0, "typeId": "type:shop/Quantity",
					"constraints": Record{"min": -2 + int((bits>>3)&3), "max": 4 - int((bits>>5)&3)}})
			}
			if profile&2 != 0 {
				fields = append(fields, Record{"name": "child", "typeId": "type:shop/Request", "optional": true, "nullable": false})
			}
			section, id := "routes", "route:shop/pay"
			if profile&1 != 0 {
				section, id = "tools", "tool:shop/pay"
			}
			return Record{section: []any{Record{"id": id, "inputTypeId": "type:shop/Request"}},
				"types": []any{
					Record{"id": "type:shop/Request", "kind": "record", "fields": fields},
					Record{"id": "type:shop/Quantity", "kind": "scalar", "representation": "integer"},
				}}
		}
		expected := false
		for value := omitted; value <= 4; value++ {
			expected = expected || accepts(old, value) && !accepts(next, value)
		}
		before, after := build(old), build(next)
		got := Compare(before, after)
		if got.Breaking != expected || got.Breaking != slices.ContainsFunc(got.Changes, func(c Difference) bool { return c.Breaking }) {
			t.Fatalf("old=%08b new=%08b, expected breaking=%t, got %+v", old, next, expected, got)
		}
		if again := Compare(before, after); !reflect.DeepEqual(again, got) {
			t.Fatalf("nondeterministic compatibility report: %+v and %+v", got, again)
		}
	})
}

// This graph has shared subtrees and can cycle back to an ancestor. The
// number of paths grows exponentially but each type pair needs one visit.
func FuzzRecursiveTypeDiff(f *testing.F) {
	f.Add(byte(3), byte(1), false)
	f.Add(byte(7), byte(2), true)
	f.Fuzz(func(t *testing.T, size, back byte, changed bool) {
		depth := 1 + int(size%32)
		id := func(n int) string { return fmt.Sprintf("type:shop/T%d", n) }
		build := func(narrow bool) Record {
			types := []any{}
			for i := range depth {
				next := i + 1
				if next == depth {
					next = int(back) % depth
				}
				types = append(types, Record{"id": id(i), "kind": "record", "fields": []any{
					Record{"name": "left", "typeId": id(next), "optional": true, "nullable": false},
					Record{"name": "right", "typeId": id(next), "optional": true, "nullable": false},
				}})
			}
			if narrow {
				Rows(types[depth-1].(Record), "fields")[0]["optional"] = false
			}
			return Record{"operations": []any{Record{"id": "operation:shop/pay", "inputTypeId": id(0)}}, "types": types}
		}
		before, after := build(false), build(changed)
		diff := Compare(before, after)
		if diff.Breaking != changed || len(diff.Changes) > 1 || !changed && len(diff.Changes) != 0 {
			t.Fatalf("expected at most one change per type pair, got %d changes, breaking=%v", len(diff.Changes), diff.Breaking)
		}
		slices.Reverse(after["types"].([]any))
		if !reflect.DeepEqual(Compare(before, after), diff) {
			t.Fatal("type declaration order changed the diff")
		}
	})
}

// A client can send any value in the old input domain. For responses it
// must be able to receive every value in the new output domain.
func FuzzListCompatibility(f *testing.F) {
	f.Add(byte(0), byte(1), true)
	f.Add(byte(1), byte(2), true)
	f.Add(byte(3), byte(1), false)
	f.Add(byte(32), byte(151), false)
	f.Add(byte(16), byte(18), true)
	f.Add(byte(1), byte(0), false)
	f.Add(byte(16), byte(34), true)
	f.Fuzz(checkListCompatibility)
}

// Exhaust all encoded profiles during release verification. Ordinary test
// runs replay the named seeds, while fuzz runs also explore new inputs.
func TestListCompatibilityExhaustive(t *testing.T) {
	if os.Getenv("GROOT_ACCEPTANCE") != "1" {
		t.Skip("set GROOT_ACCEPTANCE=1 to check every list profile")
	}
	for old := range 256 {
		for next := range 256 {
			checkListCompatibility(t, byte(old), byte(next), true)
			checkListCompatibility(t, byte(old), byte(next), false)
		}
	}
}

func checkListCompatibility(t *testing.T, old, next byte, request bool) {
	limits := func(bits byte) (int, int) {
		low := int(bits >> 2 & 3)
		return low, low + int(bits>>4&3)
	}
	model := func(bits byte) Record {
		low, high := limits(bits)
		constraints := Record{"maxLength": high}
		if low > 0 || bits&1 != 0 {
			constraints["minLength"] = low
		}
		if bits&3 != 0 {
			constraints["unique"] = bits&2 != 0
		}
		list := Record{"id": "type:store/List", "kind": "list", "constraints": constraints, "elementTypeId": "type:store/Item"}
		if bits&192 != 0 {
			list["nullable"] = bits&128 != 0
		}
		contract := Record{"id": "tool:store/list"}
		if request {
			contract["inputTypeId"] = list["id"]
		} else {
			contract["outputTypeId"] = list["id"]
		}
		return Record{"tools": []any{contract}, "types": []any{list, Record{"id": "type:store/Item", "kind": "scalar", "representation": "string"}}}
	}
	// Enumerate lengths with and without a repeated string, plus null.
	domain := func(bits byte) uint32 {
		low, high := limits(bits)
		var values uint32
		for length := low; length <= high; length++ {
			values |= 1 << length
			if length >= 2 && bits&2 == 0 {
				values |= 1 << (length + 8)
			}
		}
		if bits&128 != 0 {
			values |= 1 << 16
		}
		return values
	}
	from, to := domain(old), domain(next)
	if !request {
		from, to = to, from
	}
	before, after := model(old), model(next)
	diff := Compare(before, after)
	if diff.Breaking != (from&^to != 0) || (len(diff.Changes) == 0) != (from == to) {
		t.Fatalf("bits %08b -> %08b request=%v: domains %b %b, got %+v", old, next, request, from, to, diff)
	}
	storageChanged := false
	storageShape(Build(before).Items, Build(after).Items, "type:store/List", map[string]bool{},
		func(string, bool) { storageChanged = true })
	if storageChanged != (from != to) {
		t.Fatalf("storage shapes for %08b -> %08b disagree with list domains %b and %b", old, next, from, to)
	}
}

// Exercise each set independently, keeping numbers, strings and booleans
// distinct. Ordered middleware and storage keys are deliberately not shuffled.
func FuzzLinkAcceptancePermutations(f *testing.F) {
	f.Add([]byte{0, 1, 2, 3, 4, 5, 6, 7})
	f.Add([]byte{255, 13, 93, 0, 12})
	f.Fuzz(func(t *testing.T, data []byte) {
		if len(data) > 512 {
			return
		}
		pos := 0
		next := func() byte {
			if len(data) == 0 {
				return 0
			}
			value := data[pos%len(data)]
			pos++
			return value
		}
		permute := func(values []any) {
			for i := len(values) - 1; i > 0; i-- {
				j := int(next()) % (i + 1)
				values[i], values[j] = values[j], values[i]
			}
		}
		build := func() Record {
			model := storageSetModel()
			model["links"] = []any{Record{
				"id": "link:shop/save", "fromId": "operation:shop/pay",
				"toId": "operation:remote/save", "toService": "remote", "transport": "http",
				"accepts": []any{"1", int64(1), true, false, int64(-1)},
			}}
			model["operations"] = []any{Record{
				"id": "operation:shop/pay", "portIds": []any{"port:shop/inbound/A", "port:shop/inbound/B", "port:shop/inbound/C"},
				"permissions": []any{"read", "write", "review"}, "errorIds": []any{"error:shop/one", "error:shop/two"},
				"middleware": []any{"first", "second"},
			}}
			model["events"] = []any{Record{
				"id": "event:shop/change", "consumers": []any{"operation:shop/a", "operation:shop/b", "operation:shop/c"},
			}}
			model["telemetry"] = []any{Record{
				"id": "telemetry:shop/duration", "attributes": []any{"one", "two", "three"},
				"operationIds": []any{"operation:shop/a", "operation:shop/b"},
			}}
			model["configuration"] = []any{Record{
				"key": "shop.backend", "type": "provider", "lifecycle": "startup",
				"values": []any{"memory", "postgres", "other"}, "aliases": []any{"shop.old", "GROOT_LEGACY", "shop.previous"},
			}}
			return model
		}
		before, after := build(), build()
		link := Rows(after, "links")[0]
		permute(link["accepts"].([]any))
		operation := Rows(after, "operations")[0]
		for _, key := range []string{"portIds", "permissions", "errorIds"} {
			permute(operation[key].([]any))
		}
		permute(Rows(after, "events")[0]["consumers"].([]any))
		telemetry := Rows(after, "telemetry")[0]
		for _, key := range []string{"attributes", "operationIds"} {
			permute(telemetry[key].([]any))
		}
		configuration := Rows(after, "configuration")[0]
		for _, key := range []string{"values", "aliases"} {
			permute(configuration[key].([]any))
		}
		storage := Rows(after, "storage")[0]
		for _, key := range []string{"guarantees", "atomicWith"} {
			permute(storage[key].([]any))
		}
		permute(Rows(storage, "implementations")[0]["indexes"].([]any))
		for _, item := range Rows(after, "types") {
			if item["kind"] == "union" {
				permute(item["memberTypeIds"].([]any))
			}
			if item["kind"] == "enum" {
				permute(item["values"].([]any))
			}
		}
		if diff := Compare(before, after); diff.Breaking || len(diff.Changes) != 0 {
			t.Fatalf("set reorder reported change: %+v", diff)
		}
		values := link["accepts"].([]any)
		remove := int(next()) % len(values)
		link["accepts"] = append(values[:remove:remove], values[remove+1:]...)
		if diff := Compare(before, after); !diff.Breaking || !slices.ContainsFunc(diff.Changes, func(change Difference) bool {
			return change.Section == "links" && change.Change == "changed accepts" && change.Breaking
		}) {
			t.Fatalf("removed typed value was not breaking: %+v", diff)
		}
	})
}
