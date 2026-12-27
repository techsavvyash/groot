package modelquery

import (
	"slices"
	"testing"
)

func TestLinkAcceptsReorderingPreservesCompatibility(t *testing.T) {
	model := func(accepts []any) Record {
		return Record{"links": []any{Record{"id": "link:shop/notify", "fromId": "operation:shop/pay", "toService": "remote", "toId": "operation:remote/save", "transport": "http", "accepts": accepts}}}
	}
	before := model([]any{"1", int64(1), true, false})
	after := model([]any{false, true, int64(1), "1"})
	if diff := Compare(before, after); diff.Breaking || len(diff.Changes) != 0 {
		t.Fatalf("reordering accepted values changed compatibility: %+v", diff)
	}
	// Replacing a scalar with a different type keeps the number of entries.
	for _, pair := range [][2]any{{"1", int64(1)}, {true, int64(1)}, {"true", true}} {
		if diff := Compare(model([]any{pair[0]}), model([]any{pair[1]})); !diff.Breaking {
			t.Errorf("interchanged typed values %#v: %+v", pair, diff)
		}
	}
	for _, values := range [][]any{{"1", true, false}, {int64(1), true, false}, {"1", int64(1), false}} {
		diff := Compare(before, model(values))
		if !diff.Breaking || !slices.ContainsFunc(diff.Changes, func(change Difference) bool {
			return change.Section == "links" && change.Change == "changed accepts" && change.Breaking
		}) {
			t.Errorf("substantive removal %v not breaking: %+v", values, diff)
		}
	}
}

func TestOrderedDeclarationsStayOrdered(t *testing.T) {
	makeModel := func(middleware, key []any) Record {
		return Record{
			"operations": []any{Record{"id": "operation:shop/pay", "middleware": middleware}},
			"storage":    []any{Record{"id": "storage:shop/orders", "key": key}},
		}
	}
	diff := Compare(makeModel([]any{"first", "second"}, []any{"tenant", "order"}), makeModel([]any{"second", "first"}, []any{"order", "tenant"}))
	if !slices.ContainsFunc(diff.Changes, func(change Difference) bool { return change.Change == "changed middleware" }) {
		t.Fatalf("middleware reorder was ignored: %+v", diff)
	}
	if !slices.ContainsFunc(diff.Changes, func(change Difference) bool {
		return change.Section == "storage" && change.Change == "changed key" && change.Breaking
	}) {
		t.Fatalf("storage key reorder was ignored: %+v", diff)
	}
}

func TestConfigurationSetDeclarationsIgnoreOrder(t *testing.T) {
	model := func(values, aliases []any) Record {
		return Record{"configuration": []any{Record{"key": "shop.backend", "type": "provider", "lifecycle": "startup", "values": values, "aliases": aliases}}}
	}
	before := model([]any{"memory", "postgres"}, []any{"shop.old", "GROOT_LEGACY"})
	empty := model([]any{"memory"}, []any{})
	omitted := model([]any{"memory"}, []any{})
	delete(Rows(omitted, "configuration")[0], "aliases")
	if diff := Compare(empty, omitted); len(diff.Changes) != 0 {
		t.Fatalf("empty and omitted aliases should agree: %+v", diff)
	}
	after := model([]any{"postgres", "memory"}, []any{"GROOT_LEGACY", "shop.old"})
	if diff := Compare(before, after); len(diff.Changes) != 0 {
		t.Fatalf("set reordering changed configuration: %+v", diff)
	}
	after = model([]any{"memory"}, []any{"shop.old", "GROOT_LEGACY"})
	if diff := Compare(before, after); !slices.ContainsFunc(diff.Changes, func(change Difference) bool { return change.Change == "changed values" && change.Breaking }) {
		t.Fatalf("removed enum value not breaking: %+v", diff)
	}
	after = model([]any{"memory", "postgres"}, []any{"shop.old"})
	if diff := Compare(before, after); !slices.ContainsFunc(diff.Changes, func(change Difference) bool { return change.Change == "changed aliases" && change.Breaking }) {
		t.Fatalf("removed alias not breaking: %+v", diff)
	}
}
