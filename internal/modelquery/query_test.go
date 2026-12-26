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
