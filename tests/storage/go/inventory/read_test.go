package inventory

import (
	"context"
	"slices"
	"testing"
)

type readerFunc func(context.Context, string, Criteria) ([]Stock, error)

func (f readerFunc) List(ctx context.Context, workspace string, query Criteria) ([]Stock, error) {
	return f(ctx, workspace, query)
}

func TestReadAuthorizesBeforeLookupAndSharesAllowedFacts(t *testing.T) {
	calls := 0
	port := readerFunc(func(_ context.Context, workspace string, query Criteria) ([]Stock, error) {
		calls++
		if workspace != "north" || query.Mode != "strong" || query.Limit != 2 {
			t.Fatalf("unexpected read scope or query: %s %+v", workspace, query)
		}
		return []Stock{{Workspace: workspace, SKU: "blue", Version: 8}, {Workspace: workspace, SKU: "red", Available: 7, Version: 1}}, nil
	})
	request := ReadRequest{Workspace: "north", Actor: "alex", CanReserve: true, Query: Criteria{Mode: "strong", Limit: 2}}
	if got := Read(t.Context(), port, request); got.Outcome != "forbidden" || calls != 0 {
		t.Fatalf("denied read reached storage: %+v", got)
	}
	request.Authorized = true
	views := PresentRead(Read(t.Context(), port, request))
	if calls != 1 || len(views.Data) != 2 || !slices.Equal(views.Data[1].Actions, []string{"reserve"}) ||
		views.Screen[0].Reserve || !views.Screen[1].Reserve || views.Tool[0].Reserve || !views.Tool[1].Reserve {
		t.Fatalf("presentations diverged from one authorized read: %+v", views)
	}
}
