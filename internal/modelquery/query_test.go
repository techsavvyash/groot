package modelquery

import (
	"crypto/sha256"
	"encoding/hex"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func TestImpactFollowsBindingsAndRequirements(t *testing.T) {
	model := Record{
		"providers":    []any{Record{"id": "provider:shipping/Quote"}, Record{"id": "provider:shipping/Prices"}},
		"ports":        []any{Record{"id": "port:shipping/outbound/Prices"}},
		"requirements": []any{Record{"id": "requirement:shipping/prices", "consumerId": "provider:shipping/Quote", "portId": "port:shipping/outbound/Prices"}},
		"bindings":     []any{Record{"requirementId": "requirement:shipping/prices", "targetId": "provider:shipping/Prices"}},
	}
	index := Build(model)
	impact, err := index.Impact("provider:shipping/Prices")
	if err != nil || !slices.Contains(impact.Dependents, "provider:shipping/Quote") {
		t.Fatalf("got %+v, %v", impact, err)
	}
	context, err := index.Context("provider:shipping/Quote")
	if err != nil || context.Items["provider:shipping/Prices"] == nil || !strings.Contains(Mermaid(context.Graph), "dependsOn") {
		t.Fatalf("context %+v, %v", context, err)
	}
}

func TestCompatibilityTracksDirectionAndConsumerEnums(t *testing.T) {
	model := func(required, includeResponse bool, values []any) Record {
		requestFields := []any{}
		if required {
			requestFields = append(requestFields, Record{"name": "currency", "optional": false})
		}
		responseFields := []any{}
		if includeResponse {
			responseFields = append(responseFields, Record{"name": "amount", "optional": false})
		}
		return Record{"name": "shipping",
			"operations": []any{Record{"id": "operation:shipping/quote", "inputTypeId": "type:shipping/request", "outputTypeId": "type:shipping/response"}},
			"types": []any{
				Record{"id": "type:shipping/request", "fields": requestFields},
				Record{"id": "type:shipping/response", "fields": responseFields, "values": values},
			},
			"links": []any{Record{"id": "link:shipping/read", "toService": "shipping", "toId": "operation:shipping/quote", "accepts": []any{"old"}}},
		}
	}
	diff := Compare(model(false, true, []any{"old"}), model(true, false, []any{"old", "new"}))
	for _, text := range []string{"input.currency added", "output.amount removed", "output added enum value"} {
		if !slices.ContainsFunc(diff.Changes, func(change Difference) bool { return change.Change == text && change.Breaking }) {
			t.Errorf("missing breaking %s: %+v", text, diff)
		}
	}
}

func TestWorkspaceLinksAndStorageChecks(t *testing.T) {
	workspace := Workspace{Services: []Service{
		{Model: Record{"name": "sender", "links": []any{Record{"id": "link:sender/quote", "toService": "shipping", "toId": "operation:shipping/quote", "transport": "http"}}}},
		{Model: Record{"name": "shipping", "operations": []any{Record{"id": "operation:shipping/quote"}},
			"hosts":  []any{Record{"id": "host:http", "transport": "http", "enabled": true}},
			"routes": []any{Record{"id": "route:shipping/quote", "hostId": "host:http", "operationId": "operation:shipping/quote"}}}},
	}}
	graph, err := workspace.Dependencies()
	if err != nil || !slices.Contains(graph.Edges, Edge{From: "sender/link:sender/quote", To: "shipping/operation:shipping/quote", Kind: "http"}) {
		t.Fatalf("workspace graph %+v, %v", graph, err)
	}
	workspace.Services = workspace.Services[:1]
	if _, err := workspace.Dependencies(); err == nil {
		t.Fatal("accepted missing workspace target")
	}
	dir := t.TempDir()
	sql := []byte("CREATE TABLE rates (id bigint);\n")
	hash := sha256.Sum256(sql)
	if err := os.WriteFile(filepath.Join(dir, "rates.sql"), sql, 0644); err != nil {
		t.Fatal(err)
	}
	port := "port:shipping/prices"
	migration := Record{"id": "schema-v1", "source": Record{"file": "rates.sql"}, "checksum": hex.EncodeToString(hash[:])}
	model := Record{
		"ports":     []any{Record{"id": port, "moduleId": "module:shipping", "direction": "outbound"}},
		"providers": []any{Record{"id": "provider:shipping/Prices", "portIds": []any{port}}},
		"storage": []any{Record{
			"id": "storage:shipping/prices", "moduleId": "module:shipping", "portId": port,
			"implementations": []any{Record{"providerId": "provider:shipping/Prices", "migrations": []any{migration}}},
		}},
	}
	if err := CheckStorage(dir, model); err != nil {
		t.Fatal(err)
	}
	migration["checksum"] = strings.Repeat("0", 64)
	if err := CheckStorage(dir, model); err == nil {
		t.Fatal("accepted a changed migration checksum")
	}
}

func TestNestedTypeCompatibilityAndExactBounds(t *testing.T) {
	build := func(bound string, swap, widen bool) Record {
		first, second := "type:shop/Bound", "type:shop/Text"
		if swap {
			first, second = second, first
		}
		variants := []any{"type:shop/Text"}
		if widen {
			variants = append(variants, "type:shop/Bound")
		}
		return Record{"operations": []any{
			Record{"id": "operation:shop/request", "inputTypeId": "type:shop/Result"},
			Record{"id": "operation:shop/response", "outputTypeId": "type:shop/Variants"},
		}, "types": []any{
			Record{"id": "type:shop/Result", "kind": "result", "successTypeId": "type:shop/Instance", "errorTypeId": "type:shop/Text"},
			Record{"id": "type:shop/Instance", "kind": "instance", "argumentTypeIds": []any{"type:shop/Tuple"}},
			Record{"id": "type:shop/Tuple", "kind": "tuple", "memberTypeIds": []any{first, second}},
			Record{"id": "type:shop/Bound", "kind": "scalar", "representation": "integer", "constraints": Record{"minimum": bound}},
			Record{"id": "type:shop/Text", "kind": "scalar", "representation": "string"},
			Record{"id": "type:shop/Variants", "kind": "discriminatedUnion", "discriminator": "kind", "memberTypeIds": variants},
		}}
	}
	before := build("9007199254740992", false, false)
	for _, test := range []struct {
		name, want string
		after      Record
	}{
		{"decimal", "input.successTypeId[0][0] changed constraints", build("9007199254740993", false, false)},
		{"tuple", "input.successTypeId[0] reordered tuple members", build("9007199254740992", true, false)},
		{"response union", "output added discriminatedUnion member", build("9007199254740992", false, true)},
	} {
		t.Run(test.name, func(t *testing.T) {
			diff := Compare(before, test.after)
			if !slices.ContainsFunc(diff.Changes, func(change Difference) bool { return change.Breaking && change.Change == test.want }) {
				t.Fatalf("missing %q in %+v", test.want, diff)
			}
		})
	}
}

func TestConditionalRequirementsAndProviderDefaults(t *testing.T) {
	model := func(def string, condition Record) Record {
		var when any
		if condition != nil {
			when = condition
		}
		return Record{"configuration": []any{
			Record{"key": "shop.store", "type": "provider", "default": def},
			Record{"key": "shop.dsn", "type": "string", "required": true, "when": when},
		}}
	}
	when := Record{"key": "shop.store", "equals": "postgres"}
	assertBreaking := func(before, after Record, want bool) {
		t.Helper()
		if diff := Compare(before, after); diff.Breaking != want {
			t.Fatalf("breaking = %t for %+v", diff.Breaking, diff)
		}
	}
	assertBreaking(model("memory", when), model("memory", nil), true)
	assertBreaking(model("memory", nil), model("memory", when), false)
	assertBreaking(model("memory", nil), model("postgres", when), false)
	assertBreaking(model("memory", when), model("postgres", when), true)
	assertBreaking(model("postgres", when), model("memory", when), false)
}

func TestWorkspaceChecksAcceptedOutputsByService(t *testing.T) {
	const op = "operation:shop/pay"
	const typeID = "type:shop/status"
	makeService := func(name string, values ...any) Service {
		return Service{Model: Record{
			"name":       name,
			"operations": []any{Record{"id": op, "outputTypeId": typeID}},
			"types":      []any{Record{"id": typeID, "kind": "enum", "values": values}},
			"hosts":      []any{Record{"id": "host:http", "transport": "http", "enabled": true}},
			"routes":     []any{Record{"id": "route:shop/pay", "operationId": op, "hostId": "host:http"}},
		}}
	}
	local, remote := makeService("merchant", "local"), makeService("remote", "paid")
	link := Record{"id": "link:shop/pay", "fromId": op, "toId": op, "toService": "remote", "transport": "http", "accepts": []any{"paid"}}
	local.Model["links"] = []any{link}
	before := Workspace{Services: []Service{local, remote}}
	if _, err := before.Dependencies(); err != nil {
		t.Fatal(err)
	}
	otherLocal := makeService("merchant", "local", "updated")
	otherLocal.Model["links"] = []any{link}
	if diff := CompareWorkspaces(before, Workspace{Services: []Service{otherLocal, remote}}); diff.Breaking {
		t.Fatalf("local operation with matching ID inherited remote accepts: %+v", diff)
	}
	after := Workspace{Services: []Service{local, makeService("remote", "paid", "voided")}}
	if _, err := after.Dependencies(); err == nil {
		t.Fatal("accepted a missing output value")
	}
	if diff := CompareWorkspaces(before, after); !diff.Breaking {
		t.Fatalf("missing incoming compatibility break: %+v", diff)
	}
	delete(link, "accepts")
	if _, err := after.Dependencies(); err != nil {
		t.Fatalf("closed consumer values inferred without evidence: %v", err)
	}
	link["transport"] = "queue"
	link["queue"] = "work"
	if _, err := after.Dependencies(); err == nil {
		t.Fatal("accepted undeclared queue consumer")
	}
	link["transport"] = "custom"
	if _, err := after.Dependencies(); err == nil {
		t.Fatal("accepted unverifiable custom link")
	}
}

func TestCompatibilityTracksExposedContractAndLinkTiming(t *testing.T) {
	before := Record{
		"hosts":  []any{Record{"id": "host:http", "enabled": true, "transport": "http"}},
		"events": []any{Record{"id": "event:orders/completed", "channel": "v1", "version": "1", "payloadTypeId": "type:orders/payload"}},
		"errors": []any{Record{"id": "error:orders/invalid", "code": "orders.invalid", "status": 400}},
		"links":  []any{Record{"id": "link:orders/submit", "timeoutMs": 100}},
	}
	after := Record{
		"hosts":  []any{Record{"id": "host:http", "enabled": false, "transport": "http"}},
		"events": []any{Record{"id": "event:orders/completed", "channel": "v2", "version": "2"}},
		"errors": []any{Record{"id": "error:orders/invalid", "code": "orders.invalid", "status": 422}},
		"links":  []any{Record{"id": "link:orders/submit", "timeoutMs": 200}},
	}
	diff := Compare(before, after)
	for _, expected := range []Difference{
		{"wire", "host:http", "withdrew an enabled host", true},
		{"events", "event:orders/completed", "changed channel", true},
		{"events", "event:orders/completed", "changed version", true},
		{"errors", "error:orders/invalid", "changed status", true},
		{"retry", "link:orders/submit", "changed retry or deadline policy", false},
	} {
		if !slices.Contains(diff.Changes, expected) {
			t.Errorf("missing %+v in %+v", expected, diff.Changes)
		}
	}
}

func TestCompatibilitySeparatesBehaviorFromOperationalChanges(t *testing.T) {
	model := func() Record {
		return Record{
			"operations": []any{Record{"id": "operation:orders/get", "idempotent": true}},
			"tools": []any{Record{
				"id": "tool:orders/get", "operationId": "operation:orders/get", "readOnly": true,
				"permissions": []any{"orders.read", "orders.list"},
			}},
			"hosts": []any{Record{"id": "host:mcp", "enabled": true, "graceMs": 1000}},
			"telemetry": []any{Record{
				"id": "telemetry:orders", "name": "orders.lookup", "kind": "span",
				"operationIds": []any{"operation:orders/get"}, "attributes": []any{"outcome", "transport"},
			}},
		}
	}
	before, after := model(), model()
	tool, instrument := Rows(after, "tools")[0], Rows(after, "telemetry")[0]
	slices.Reverse(tool["permissions"].([]any))
	slices.Reverse(instrument["attributes"].([]any))
	if diff := Compare(before, after); len(diff.Changes) != 0 {
		t.Fatalf("non-semantic reordering reported as a change: %+v", diff)
	}
	instrument["attributes"] = []any{"outcome"}
	Rows(after, "hosts")[0]["graceMs"] = 500
	if diff := Compare(before, after); diff.Breaking || len(diff.Changes) != 2 ||
		!slices.Contains(diff.Changes, Difference{"operational", "telemetry:orders", "changed instrument", false}) ||
		!slices.Contains(diff.Changes, Difference{"operational", "host:mcp", "changed graceMs", false}) {
		t.Fatalf("expected two operational changes: %+v", diff)
	}
	tool["readOnly"] = false
	delete(Rows(after, "operations")[0], "idempotent")
	diff := Compare(before, after)
	if !diff.Breaking ||
		!slices.Contains(diff.Changes, Difference{"behavior", "operation:orders/get", "changed idempotent guarantee", true}) ||
		!slices.Contains(diff.Changes, Difference{"behavior", "tool:orders/get", "changed readOnly guarantee", true}) {
		t.Fatalf("operation guarantees silently withdrawn: %+v", diff)
	}
	if diff := Compare(after, before); diff.Breaking {
		t.Fatalf("adding a guarantee should be compatible: %+v", diff)
	}
	tool["operationId"] = "operation:orders/cancel"
	if diff := Compare(before, after); !slices.Contains(diff.Changes, Difference{"wire", "tool:orders/get", "changed operationId", true}) {
		t.Fatalf("rebound MCP tool was missed: %+v", diff)
	}
}

func TestGuardImpactDoesNotReadReferencesFromLiterals(t *testing.T) {
	const id = "workflow:shop/dispatch"
	index := Build(Record{
		"configuration": []any{Record{"key": "shop.weight"}, Record{"key": "shop.fake"}},
		"workflows": []any{Record{"id": id, "edges": []any{Record{
			"on": "condition", "condition": "(input.weight <= config(\"shop.weight\")) && (input.text == \"config(\\\"shop.fake\\\")\")",
		}}}},
	})
	expected := Edge{From: id, To: "config:shop.weight", Kind: "guard"}
	if len(index.Graph.Edges) != 1 || index.Graph.Edges[0] != expected {
		t.Fatal(index.Graph.Edges)
	}
}

func TestFaultDetailChangesAreBreaking(t *testing.T) {
	model := func(details Record) Record {
		entry := Record{"id": "error:invoices/limit", "status": 412, "code": "invoices.limit"}
		if details != nil {
			entry["details"] = details
		}
		return Record{"errors": []any{entry}}
	}
	before := model(Record{"limit": "integer", "currency": "string"})
	change := Difference{"errors", "error:invoices/limit", "changed details", true}
	for _, shape := range []Record{nil, {"limit": "integer"}, {"limit": "number", "currency": "string"}, {"amount": "integer", "currency": "string"}} {
		after := model(shape)
		for _, diff := range []Diff{Compare(before, after), Compare(after, before)} {
			if !slices.Contains(diff.Changes, change) {
				t.Errorf("expected %v with %v, got %v", change, shape, diff.Changes)
			}
		}
	}
	if diff := Compare(before, model(Record{"currency": "string", "limit": "integer"})); len(diff.Changes) != 0 {
		t.Errorf("object ordering changed the contract: %v", diff.Changes)
	}
}
