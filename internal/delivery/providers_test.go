package delivery

import (
	"bytes"
	"maps"
	"os"
	"testing"

	"github.com/techsavvyash/groot/internal/filetree"
	"github.com/techsavvyash/groot/internal/modelquery"
)

func providerModel() modelquery.Record {
	family := func(name, selector string) any {
		return modelquery.Record{"id": "family:shop/" + name, "selectorKey": "shop." + selector + ".provider",
			"candidates": []any{modelquery.Record{"name": "memory"}, modelquery.Record{"name": "postgres"}}}
	}
	return modelquery.Record{"families": []any{family("writer", "storage"), family("reader", "storage"), family("cache", "cache")}}
}

func TestProviderChoices(t *testing.T) {
	model := providerModel()
	for _, tc := range []struct {
		want, got map[string]string
	}{
		{nil, nil},
		{map[string]string{"family:shop/writer": "postgres", "family:shop/reader": "postgres"}, map[string]string{"family:shop/reader": "postgres"}},
		{map[string]string{"family:shop/writer": "memory", "family:shop/reader": "memory", "family:shop/cache": "postgres"}, map[string]string{"family:shop/writer": "memory", "family:shop/cache": "postgres"}},
	} {
		got, err := modelquery.ProviderChoices(model, tc.got)
		if err != nil || !maps.Equal(got, tc.want) {
			t.Fatalf("%v resolved to %v, want %v, err=%v", tc.got, got, tc.want, err)
		}
	}
	for _, bad := range []map[string]string{
		{"family:shop/cache": "absent"}, {"family:shop/unknown": "memory"},
		{"family:shop/reader": "memory", "family:shop/writer": "postgres"},
	} {
		if _, err := modelquery.ProviderChoices(model, bad); err == nil {
			t.Fatalf("accepted %v", bad)
		}
	}
}

func TestProviderDeliveryTransitions(t *testing.T) {
	root, err := os.OpenRoot(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()
	if err := root.MkdirAll("node_modules/@groot/typescript-runtime/dist", 0755); err != nil {
		t.Fatal(err)
	}
	source, err := SourceDigest(root, "typescript")
	if err != nil {
		t.Fatal(err)
	}
	model := providerModel()
	meta := Metadata{Version: 1, CLI: "test", IR: "2.0", Runtime: "test", Language: "typescript", Project: "shop", Entrypoint: "dist/app/index.js", SourceSHA256: source}
	file := filetree.ExistingFile([]byte("export {}\n"), 0644)
	publish := func(selected string) {
		t.Helper()
		meta.Providers = nil
		assets := map[string]filetree.File{"dist/app/index.js": file}
		for _, name := range []string{"memory", "postgres"} {
			if selected == "" || selected == name {
				assets["dist/app/"+name+".js"] = file
			}
		}
		if selected != "" {
			meta.Providers = map[string]string{"family:shop/cache": selected}
		}
		mirrors := map[string]filetree.File{}
		for name, value := range assets {
			if path, ok := TypeScriptMirror(name); ok {
				mirrors[path] = value
			}
		}
		if err := Publish(root, meta, model, assets, nil, mirrors); err != nil {
			t.Fatal(err)
		}
		if err := Verify(root, "typescript", "shop", "test", "test", model); err != nil {
			t.Fatal(err)
		}
	}
	publish("")
	publish("memory")
	for _, name := range []string{"dist/app/postgres.js", "dist/postgres.js"} {
		if _, err := root.Stat(name); !os.IsNotExist(err) {
			t.Fatalf("stale %s: %v", name, err)
		}
	}
	manifest, err := root.ReadFile(ManifestPath)
	if err != nil {
		t.Fatal(err)
	}
	tampered := bytes.Replace(manifest, []byte(`"family:shop/cache": "memory"`), []byte(`"family:shop/cache": "postgres"`), 1)
	if err := root.WriteFile(ManifestPath, tampered, 0644); err != nil {
		t.Fatal(err)
	}
	if err := Verify(root, "typescript", "shop", "test", "test", model); err == nil {
		t.Fatal("accepted a forged build choice")
	}
	if err := root.WriteFile(ManifestPath, manifest, 0644); err != nil {
		t.Fatal(err)
	}
	publish("postgres")
	if _, err := root.Stat("dist/memory.js"); !os.IsNotExist(err) {
		t.Fatal("stale memory adapter")
	}
	publish("")
	if _, err := root.Stat("dist/groot/providers.json"); !os.IsNotExist(err) {
		t.Fatal("stale fixed choices")
	}
}
