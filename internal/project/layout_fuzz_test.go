package project

import (
	"bytes"
	"encoding/json"
	"reflect"
	"testing"

	"gopkg.in/yaml.v3"
)

// Once Groot accepts a project, upgrading or re-encoding it must keep all
// settings and all planned declarations. Only the manifest version changes.
func FuzzProjectDocument(f *testing.F) {
	f.Add([]byte("version: 1\nname: shipping\nlanguage: go\n"))
	f.Add([]byte("version: 2\nname: orders\nlanguage: typescript\nconfig: {directory: deployment}\n"))
	f.Add([]byte("version: 2\nname: orders\nlanguage: go\nplan:\n  module: example.com/orders\n  modules: [{name: billing, services: [{name: issue}]}]\n"))
	f.Add([]byte("version: 2\nname: orders\nlanguage: typescript\nplan: {generate: [{kind: module, target: billing}]}\n"))
	f.Fuzz(func(t *testing.T, data []byte) {
		settings, plan, err := ParseDocument(data)
		if err != nil {
			return
		}
		output, err := WithPlan(data, plan)
		if err != nil {
			t.Fatal(err)
		}
		settings.Version = 2
		reloaded, intent, err := ParseDocument(output)
		if err != nil || settings != reloaded || (plan == nil) != (intent == nil) {
			t.Fatalf("changed project profile: %v", err)
		}
		var before, after any
		if yaml.Unmarshal(plan, &before) != nil || yaml.Unmarshal(intent, &after) != nil || !reflect.DeepEqual(before, after) {
			t.Fatal("changed the contents of the generation plan")
		}
	})
}

// Every accepted state must survive rewriting without invalidating any
// ownership hashes. A second write must be byte-for-byte identical.
func FuzzGeneratorState(f *testing.F) {
	f.Add([]byte(`{"version":1,"generatedFiles":{}}`))
	digest, _ := sectionDigest(json.RawMessage("[]"))
	f.Add([]byte(`{"version":1,"operations":[],"sectionHashes":{"operations":"` + digest + `"},"generatedFiles":{}}`))
	f.Add([]byte(`{"version":1,"version":2,"generatedFiles":{}}`))
	f.Fuzz(func(t *testing.T, data []byte) {
		for _, language := range []string{"go", "typescript"} {
			state, err := DecodeState(data, language)
			if err != nil {
				continue
			}
			file, err := StateFile(state)
			if err != nil {
				t.Fatal(err)
			}
			parsed, err := DecodeState(file.Data, language)
			if err != nil {
				t.Fatal(err)
			}
			next, err := StateFile(parsed)
			if err != nil || !bytes.Equal(file.Data, next.Data) {
				t.Fatal("unstable generator state")
			}
		}
	})
}
