package modelquery

import (
	"slices"
	"strings"
	"testing"
)

func eventFixture() Record {
	return Record{"name": "shop", "operations": []any{Record{"id": "operation:shop/publish"}, Record{"id": "operation:shop/consume"}}, "types": []any{Record{"id": "type:shop/Event", "kind": "enum", "values": []any{"old"}}}, "events": []any{Record{"id": "event:shop/changed", "producerId": "operation:shop/publish", "consumers": []any{"operation:shop/consume"}, "payloadTypeId": "type:shop/Event", "channel": "events", "version": "1"}}}
}

func TestEventConsumerImpactInProjectAndWorkspace(t *testing.T) {
	model := eventFixture()
	index := Build(model)
	for _, id := range []string{"event:shop/changed", "type:shop/Event"} {
		impact, err := index.Impact(id)
		if err != nil || !slices.Contains(impact.Dependents, "operation:shop/consume") {
			t.Fatalf("%s: %+v %v", id, impact, err)
		}
		workspace := Workspace{Version: 1, Services: []Service{{Path: "shop", Model: model}}}
		graph, graphErr := workspace.Dependencies()
		if graphErr != nil {
			t.Fatal(graphErr)
		}
		workspaceIndex := Index{Graph: graph, Items: map[string]Record{}}
		for _, node := range graph.Nodes {
			workspaceIndex.Items[node.ID] = Record{}
		}
		impact, err = workspaceIndex.Impact("shop/" + id)
		if err != nil || !slices.Contains(impact.Dependents, "shop/operation:shop/consume") {
			t.Fatalf("workspace %s: %+v %v", id, impact, err)
		}
	}
}

func TestEventConsumerAndProducerChanges(t *testing.T) {
	before := eventFixture()
	after := eventFixture()
	event := Rows(after, "events")[0]
	event["consumers"] = []any{"operation:shop/new"}
	event["producerId"] = "operation:shop/new"
	diff := Compare(before, after)
	found := map[string]bool{}
	for _, change := range diff.Changes {
		if change.Section == "events" {
			found[change.Change] = change.Breaking
		}
	}
	if !found["removed consumer operation:shop/consume"] {
		t.Fatal(diff)
	}
	if breaking, ok := found["added consumer operation:shop/new"]; !ok || breaking {
		t.Fatal(diff)
	}
	if breaking, ok := found["changed producer"]; !ok || breaking {
		t.Fatal(diff)
	}
}

func TestQueueConsumerEnumAcceptanceUsesChannelVersionAndService(t *testing.T) {
	event := Rows(eventFixture(), "events")[0]
	good := Record{"toService": "shop", "toId": "operation:shop/consume", "transport": "queue", "queue": "events", "contractVersion": "1", "accepts": []any{"old"}}
	for _, tc := range []struct {
		name  string
		link  Record
		count int
	}{
		{"consumer", good, 1},
		{"event", Record{"toService": "shop", "toId": "event:shop/changed", "transport": "queue", "queue": "events", "contractVersion": "1", "accepts": []any{"old"}}, 1},
		{"other operation", Record{"toService": "shop", "toId": "operation:shop/other", "transport": "queue", "queue": "events", "accepts": []any{"old"}}, 0},
		{"other channel", Record{"toService": "shop", "toId": "operation:shop/consume", "transport": "queue", "queue": "other", "accepts": []any{"old"}}, 0},
		{"other version", Record{"toService": "shop", "toId": "operation:shop/consume", "transport": "queue", "queue": "events", "contractVersion": "9", "accepts": []any{"old"}}, 0},
		{"other service", Record{"toService": "other", "toId": "operation:shop/consume", "transport": "queue", "queue": "events", "accepts": []any{"old"}}, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := enumConsumers("shop", []Record{tc.link}, "event:shop/changed", event); len(got) != tc.count {
				t.Fatal(got)
			}
		})
	}
	before, after := eventFixture(), eventFixture()
	Rows(after, "types")[0]["values"] = []any{"old", "new"}
	base := Workspace{Version: 1, Services: []Service{{Path: "shop", Model: before}, {Path: "client", Model: Record{"name": "client", "links": []any{good}}}}}
	current := Workspace{Version: 1, Services: []Service{{Path: "shop", Model: after}, {Path: "client", Model: Record{"name": "client", "links": []any{good}}}}}
	diff := CompareWorkspaces(base, current)
	found := false
	for _, change := range diff.Changes {
		if change.ID == "shop/event:shop/changed" && strings.Contains(change.Change, "added enum value") && change.Breaking {
			found = true
		}
	}
	if !found {
		t.Fatal(diff)
	}
}
