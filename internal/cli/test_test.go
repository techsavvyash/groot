package cli

import (
	"reflect"
	"testing"

	"github.com/techsavvyash/groot/internal/modelquery"
)

func TestProviderTestMatrix(t *testing.T) {
	model := modelquery.Record{"families": []any{
		modelquery.Record{"id": "family:shop/repository", "selectorKey": "shop.repo.provider", "candidates": []any{
			modelquery.Record{"name": "postgres"}, modelquery.Record{"name": "memory"},
		}},
		modelquery.Record{"id": "family:shop/cache", "selectorKey": "shop.cache.provider", "candidates": []any{
			modelquery.Record{"name": "redis"}, modelquery.Record{"name": "local"},
		}},
	}}
	all, err := parseTests([]string{"--all-providers"})
	if err != nil {
		t.Fatal(err)
	}
	got, err := all.providerMatrix(model)
	if err != nil || len(got) != 4 {
		t.Fatalf("matrix %v, %v", got, err)
	}
	want := []string{"GROOT_ENV=test", "GROOT_SHOP__REPO__PROVIDER=memory", "GROOT_SHOP__CACHE__PROVIDER=local"}
	if !reflect.DeepEqual(got[0], want) {
		t.Fatalf("first variant %v, want %v", got[0], want)
	}
	only, err := parseTests([]string{"--provider", "shop/repository=postgres"})
	if err != nil {
		t.Fatal(err)
	}
	got, err = only.providerMatrix(model)
	if err != nil || !reflect.DeepEqual(got, [][]string{{"GROOT_ENV=test", "GROOT_SHOP__REPO__PROVIDER=postgres"}}) {
		t.Fatalf("selected variant %v, %v", got, err)
	}
	invalid, err := parseTests([]string{"--provider", "shop/repository=bad"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := invalid.providerMatrix(model); err == nil {
		t.Fatal("unknown candidate accepted")
	}
}
