package modelquery

import (
	"fmt"
	"reflect"
	"slices"
	"testing"
)

const (
	workspaceOp   = "operation:rates/quote"
	workspaceLink = "consumer/link:rates/quote"
)

func FuzzWorkspaceRegistrationImpact(f *testing.F) {
	for _, seed := range []struct{ transport, version, state byte }{
		{0, 1, 3}, {0, 2, 3}, {0, 0, 3}, {0, 1, 2}, {0, 4, 7}, {1, 2, 3},
		{1, 3, 7}, {0, 3, 7}, {0, 2, 21}, {1, 0, 26}, {0, 1, 41}, {0, 1, 67}, {0, 1, 129},
	} {
		f.Add(seed.transport, seed.version, seed.state)
	}
	f.Fuzz(func(t *testing.T, transport, version, state byte) {
		workspace, actualTransport, want, registrations := workspaceRegistrationFixture(transport, version, state, false)
		graph, err := workspace.Dependencies()
		if (err == nil) != (len(want) > 0) {
			t.Fatalf("dependency validation = %v, expected successful registrations %v", err, want)
		}
		var selected []string
		for _, edge := range graph.Edges {
			if edge.From == workspaceLink {
				if edge.Kind != actualTransport {
					t.Fatalf("unexpected link edge kind: %+v", edge)
				}
				selected = append(selected, edge.To)
			}
		}
		var expected []string
		if len(want) > 0 {
			expected = append([]string{"source/" + workspaceOp}, want...)
		}
		slices.Sort(expected)
		if !slices.Equal(selected, expected) {
			t.Fatalf("link dependencies = %v, want %v", selected, expected)
		}
		reordered, _, _, _ := workspaceRegistrationFixture(transport, version, state, true)
		same, otherErr := reordered.Dependencies()
		if !reflect.DeepEqual(graph, same) || fmt.Sprint(err) != fmt.Sprint(otherErr) {
			t.Fatal("declaration order changed workspace graph or validation")
		}
		if err != nil {
			return
		}
		assertConsumerImpact := func(id string, include bool) {
			t.Helper()
			impact, err := workspace.Impact(id)
			if err != nil {
				t.Fatal(err)
			}
			if got := slices.Contains(impact.Dependents, "consumer/"+workspaceOp); got != include {
				t.Fatalf("consumer impact of %s = %t, want %t: %v", id, got, include, impact.Dependents)
			}
		}
		assertConsumerImpact("source/"+workspaceOp, true)
		assertConsumerImpact("decoy/"+workspaceOp, false)
		for index, registration := range registrations {
			include := slices.Contains(want, "source/"+registration)
			assertConsumerImpact("source/"+registration, include)
			assertConsumerImpact(fmt.Sprintf("source/type:rates/Wire%d", index), include)
			symbolic := actualTransport == "mcp" || index == 1 || index > 2 || index == 0 && state&128 != 0
			assertConsumerImpact(fmt.Sprintf("source/config:rates.path%d", index), include && symbolic)

			updated, _, _, _ := workspaceRegistrationFixture(transport, version, state, false)
			Rows(updated.Services[0].Model, "types")[index]["values"] = []any{"A", "B"}
			diff := CompareWorkspaces(workspace, updated)
			if diff.Breaking != include {
				t.Fatalf("adding unaccepted value on %s breaking = %t, want %t: %+v", registration, diff.Breaking, include, diff)
			}
			found := slices.ContainsFunc(diff.Changes, func(change Difference) bool {
				return change.ID == "source/"+registration && change.Change == "output added enum value" && change.Breaking == include
			})
			if !found {
				t.Fatalf("missing enum change for %s: %+v", registration, diff)
			}
			if _, err := updated.Dependencies(); (err != nil) != include {
				t.Fatalf("updated workspace validation = %v, want failure %t", err, include)
			}
		}
	})
}

func workspaceRegistrationFixture(transport, version, state byte, reorder bool) (Workspace, string, []string, []string) {
	protocol, other := "http", "mcp"
	if transport%2 == 1 {
		protocol, other = other, protocol
	}
	versions := []string{"", "1", "2", "v2.4", "3", "2.5"}
	requested := int(version) % len(versions)
	// Variant 0 is v1. Variant 1 explicitly declares 2.4. Variant 2 uses a
	// numeric literal HTTP segment without the version marker, or an unversioned tool.
	versionMatches := [3][]int{{0, 1}, {0, 2, 3}, {0}}
	source := Record{
		"name": "source", "operations": []any{Record{"id": workspaceOp}},
		"hosts": []any{}, "types": []any{}, "configuration": []any{}, "routes": []any{}, "tools": []any{},
	}
	var want, registrations []string
	for index := range 5 {
		actual := protocol
		if index == 3 {
			actual = other
		}
		section, prefix := "routes", "route"
		if actual == "mcp" {
			section, prefix = "tools", "tool"
		}
		id := fmt.Sprintf("%s:rates/registration%d", prefix, index)
		typeID := fmt.Sprintf("type:rates/Wire%d", index)
		key := fmt.Sprintf("rates.path%d", index)
		host := fmt.Sprintf("host:rates/host%d", index)
		enabled := state&(1<<index) != 0
		registeredTransport := actual
		if state&32 != 0 && index == 0 {
			registeredTransport = other // The graph must ignore an incompatible host.
		}
		hostExists := index != 0 || state&64 == 0
		if hostExists {
			source["hosts"] = append(source["hosts"].([]any), Record{"id": host, "transport": registeredTransport, "enabled": enabled})
		}
		source["types"] = append(source["types"].([]any), Record{"id": typeID, "kind": "enum", "values": []any{"A"}})
		source["configuration"] = append(source["configuration"].([]any), Record{"key": key})
		op := workspaceOp
		if index == 4 {
			op = "operation:rates/unrelated"
			source["operations"] = append(source["operations"].([]any), Record{"id": op})
		}
		registration := Record{"id": id, "operationId": op, "hostId": host, "outputTypeId": typeID}
		address := "path"
		if actual == "mcp" {
			address = "name"
		}
		registration[address] = Record{"kind": "config", "key": key}
		switch index {
		case 0:
			if actual == "http" && state&128 == 0 {
				registration["path"] = Record{"kind": "literal", "value": "/v1/quote"}
			} else {
				registration["contractVersion"] = "v1"
			}
		case 1:
			registration["contractVersion"] = "2.4"
		case 2:
			if actual == "http" {
				registration["path"] = Record{"kind": "literal", "value": "/3/quote"}
			}
		}
		source[section] = append(source[section].([]any), registration)
		registrations = append(registrations, id)
		if index < len(versionMatches) && enabled && hostExists && registeredTransport == protocol && slices.Contains(versionMatches[index], requested) {
			want = append(want, "source/"+id)
		}
	}
	client := Record{
		"name": "consumer", "operations": []any{Record{"id": workspaceOp}},
		"links": []any{Record{"id": "link:rates/quote", "fromId": workspaceOp, "toService": "source",
			"toId": workspaceOp, "transport": protocol, "contractVersion": versions[requested], "accepts": []any{"A"}}},
	}
	decoy := Record{"name": "decoy", "operations": []any{Record{"id": workspaceOp}}}
	workspace := Workspace{Services: []Service{{Model: source}, {Model: client}, {Model: decoy}}}
	if reorder {
		slices.Reverse(workspace.Services)
		for _, section := range []string{"operations", "routes", "tools", "hosts", "types", "configuration"} {
			slices.Reverse(source[section].([]any))
		}
	}
	return workspace, protocol, want, registrations
}

func TestWorkspaceAcceptedValuesInTypeArgumentsAndMapKeys(t *testing.T) {
	const root = "type:rates/output"
	link := Record{"accepts": []any{"v1"}}
	newValue := Record{"id": "type:rates/Status", "kind": "enum", "values": []any{"v1", "v2"}}
	stableValue := Record{"id": "type:rates/Stable", "kind": "enum", "values": []any{"v1"}}
	for _, shape := range []Record{
		{"id": root, "kind": "instance", "baseTypeId": "type:rates/Stable", "argumentTypeIds": []any{"type:rates/Status"}},
		{"id": root, "kind": "map", "keyTypeId": "type:rates/Status", "elementTypeId": "type:rates/Stable"},
	} {
		index := Build(Record{"types": []any{shape, newValue, stableValue}})
		if err := validateAcceptedOutput(link, index, root); err == nil {
			t.Fatalf("accepted omitted finite %s value", Text(shape, "kind"))
		}
		wide := Record{"accepts": []any{"v1", "v2"}}
		if err := validateAcceptedOutput(wide, index, root); err != nil {
			t.Fatalf("explicitly accepted %s output failed: %v", Text(shape, "kind"), err)
		}
	}
}

func TestValidServicePath(t *testing.T) {
	for _, name := range []string{".", "books", "services/public API", ".hidden/日本語"} {
		if !ValidServicePath(name) {
			t.Errorf("valid service path rejected: %q", name)
		}
	}
	for _, name := range []string{"", "..", "./books", "books/.", "books/../other", "/books", "books//service", "books/", "c:books", "C:/books", "books\\service", "books\x00service", "books/\xff"} {
		if ValidServicePath(name) {
			t.Errorf("invalid service path accepted: %q", name)
		}
	}
}

func TestWorkspaceDiffOperationOutputUsesRegistrationFallback(t *testing.T) {
	for _, transport := range []byte{0, 1} {
		for _, fallback := range []bool{false, true} {
			fixture := func(expand bool) Workspace {
				workspace, _, _, registrations := workspaceRegistrationFixture(transport, 1, 3, false)
				source := workspace.Services[0].Model
				const output = "type:rates/Operation"
				Rows(source, "operations")[0]["outputTypeId"] = output
				values := []any{"A"}
				if expand {
					values = append(values, "B")
				}
				source["types"] = append(source["types"].([]any), Record{"id": output, "kind": "enum", "values": values})
				if fallback {
					delete(Build(source).Items[registrations[0]], "outputTypeId")
				}
				return workspace
			}
			before, after := fixture(false), fixture(true)
			result := CompareWorkspaces(before, after)
			if result.Breaking != fallback {
				t.Fatalf("transport=%d fallback=%t, got %+v", transport, fallback, result)
			}
		}
	}
}
