package cli

import (
	"fmt"
	"reflect"
	"slices"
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
	runs, err := all.providerMatrix(model)
	if err != nil {
		t.Fatal(err)
	}
	got := slices.Collect(runs)
	if len(got) != 4 {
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
	runs, err = only.providerMatrix(model)
	if err != nil {
		t.Fatal(err)
	}
	got = slices.Collect(runs)
	if !reflect.DeepEqual(got, [][]string{{"GROOT_ENV=test", "GROOT_SHOP__REPO__PROVIDER=postgres"}}) {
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

func TestBuildProviderOptions(t *testing.T) {
	opts, err := parseProviders([]string{"--provider", "shop/repository=postgres", "--provider=family:shop/cache=local"}, false)
	if err != nil || !reflect.DeepEqual(opts.selected, map[string]string{"family:shop/repository": "postgres", "family:shop/cache": "local"}) {
		t.Fatalf("build selections %v: %v", opts, err)
	}
	for _, args := range [][]string{
		{"--all-providers"}, {"--provider"}, {"--provider=name"}, {"--provider", "=postgres"},
		{"--provider", "shop/repository=memory", "--provider=family:shop/repository=postgres"},
	} {
		if _, err := parseProviders(args, false); err == nil {
			t.Fatalf("invalid build options accepted: %v", args)
		}
	}
}

func TestProviderMatrixStreamsSharedSelectors(t *testing.T) {
	var families []any
	for i := range 96 {
		families = append(families, modelquery.Record{
			"id":          fmt.Sprintf("family:warehouse/store%d", i),
			"selectorKey": fmt.Sprintf("warehouse.store%d.provider", i/2),
			"candidates":  []any{modelquery.Record{"name": "a"}, modelquery.Record{"name": "b"}},
		})
	}
	runs, err := (providerOptions{all: true}).providerMatrix(modelquery.Record{"families": families})
	if err != nil {
		t.Fatal(err)
	}
	count := 0
	for run := range runs {
		if len(run) != 49 {
			t.Fatalf("expected 48 independent selectors, got %d", len(run)-1)
		}
		count++
		if count == 2 {
			break
		}
	}
	if count != 2 {
		t.Fatal("missing test runs")
	}
}
