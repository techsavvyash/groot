package modelquery

import (
	"fmt"
	"reflect"
	"slices"
	"strings"
	"testing"
)

// Generate small directed type graphs with arbitrary cycles, disconnected
// subgraphs and duplicate references. Use transitive closure, independent of
// the reverse traversal used by Impact, to check every source and target.
func FuzzModelGraph(f *testing.F) {
	f.Add([]byte{0, 0, 0})
	f.Add([]byte{2, 4, 1, 6, 0})
	f.Add([]byte{255, 255, 3, 0, 4, 1, 4, 2})
	f.Fuzz(func(t *testing.T, adjacency []byte) {
		if len(adjacency) == 0 || len(adjacency) > 8 {
			return
		}
		n := len(adjacency)
		id := func(i int) string { return fmt.Sprintf("type:shop/T%d", i) }
		model := Record{"types": []any{}}
		reachable := slices.Clone(adjacency)
		for i, mask := range adjacency {
			var fields []any
			for j := range n {
				if mask&(1<<j) != 0 {
					fields = append(fields, Record{"name": fmt.Sprintf("f%d", j), "typeId": id(j)})
				}
			}
			model["types"] = append(model["types"].([]any), Record{"id": id(i), "kind": "record", "fields": fields})
		}
		for k := range n {
			for i := range n {
				if reachable[i]&(1<<k) != 0 {
					reachable[i] |= reachable[k]
				}
			}
		}
		index := Build(model)
		for j := range n {
			var want []string
			for i := range n {
				if i != j && reachable[i]&(1<<j) != 0 {
					want = append(want, id(i))
				}
			}
			got, err := index.Impact(id(j))
			if err != nil || !slices.Equal(got.Dependents, want) {
				t.Fatalf("impact for %s: got %+v (%v), want %v", id(j), got, err, want)
			}
			if _, err := index.Resolve("workflow", id(j)); err == nil {
				t.Fatal("accepted a type identifier as a workflow")
			}
			if got, err := index.ResolveAny(id(j)); err != nil || got != id(j) {
				t.Fatalf("lost exact identifier %q", id(j))
			}
			ctx, err := index.Context(id(j))
			if err != nil || ctx.Items[id(j)] == nil {
				t.Fatalf("context for %s: %v", id(j), err)
			}
			for _, edge := range ctx.Graph.Edges {
				if (edge.From != id(j) && edge.To != id(j)) || ctx.Items[edge.From] == nil || ctx.Items[edge.To] == nil {
					t.Fatalf("unexpected context edge %+v", edge)
				}
			}
		}
		slices.Reverse(model["types"].([]any))
		if !reflect.DeepEqual(index.Graph, Build(model).Graph) {
			t.Fatal("declaration order changed graph")
		}
	})
}

func TestStorageSelectionCannotSucceedWithoutCheckingRequestedStore(t *testing.T) {
	root := t.TempDir()
	model := architectureFixture(t)
	const port, store = "port:payments/outbound/Journal", "storage:payments/journal"
	for _, name := range []string{store, port, "payments/journal"} {
		got, err := SelectStorage(model, name)
		if err != nil || got != store {
			t.Fatalf("resolving %s: %s, %v", name, got, err)
		}
		if err := CheckStorage(root, model, got); err == nil || !strings.Contains(err.Error(), "missing migration") {
			t.Fatalf("%s skipped the migration check: %v", name, err)
		}
	}
	for _, id := range []string{"storage:payments/other", "operation:payments/charge"} {
		if _, err := SelectStorage(model, id); err == nil {
			t.Fatalf("accepted wrong selector %s", id)
		}
		if err := CheckStorage(root, model, id); err == nil {
			t.Fatalf("checked a nonexistent store %s", id)
		}
	}
	if err := CheckStorage(root, Record{"incomplete": []any{"storage"}}); err == nil {
		t.Fatal("empty and incomplete storage inventory passed")
	}
	if err := CheckStorage(root, Record{"storage": []any{}}); err != nil {
		t.Fatalf("explicitly empty inventory: %v", err)
	}
}
