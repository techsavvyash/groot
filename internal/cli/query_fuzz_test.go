package cli

import (
	"bytes"
	"encoding/json"
	"maps"
	"os"
	"reflect"
	"testing"

	"github.com/techsavvyash/groot/internal/fullmodel"
	"github.com/techsavvyash/groot/internal/irjson"
	"github.com/techsavvyash/groot/internal/modelquery"
)

func snapshotSeeds(t testing.TB) [][]byte {
	t.Helper()
	var seeds [][]byte
	for _, language := range []string{"go", "typescript"} {
		raw, err := os.ReadFile("../../tests/model/" + language + ".json")
		if err != nil {
			t.Fatal(err)
		}
		if _, err := decodeBaseline(raw); err != nil {
			t.Fatalf("%s fixture: %v", language, err)
		}
		seeds = append(seeds, raw)
	}
	return seeds
}

// A fast graph check may skip application assembly. Its diagnostic filter
// must never give malformed evidence or a graph error a clean bill of health.
func FuzzNativeDiagnostics(f *testing.F) {
	var snapshot map[string]any
	if err := irjson.Decode(snapshotSeeds(f)[1], &snapshot); err != nil {
		f.Fatal(err)
	}
	for _, seed := range []struct {
		mode  byte
		value string
	}{
		{0, `"error"`}, {0, `"warning"`}, {0, `"info"`}, {0, `"invalid"`}, {0, `null`},
		{1, `"error"`}, {2, `""`}, {3, `null`}, {4, `{"file":"../x","line":1}`},
		{4, `{"file":"src/x.ts","line":1e22}`}, {4, `{"file":"src/x.ts","line":2.0}`},
		{5, `["provider:checkout/Charge"]`}, {6, `null`}, {6, `[null]`}, {6, `[]`},
		{6, `[{"rule":"x","severity":"error","message":"cycle"}]`},
		{7, `null`}, {8, `"warning"`},
	} {
		f.Add(seed.mode, seed.value)
	}
	f.Fuzz(func(t *testing.T, mode byte, data string) {
		if len(data) > 2048 {
			return
		}
		var value any
		if irjson.Decode([]byte(data), &value) != nil {
			return
		}
		item := map[string]any{"rule": "groot.graph.cycle", "severity": "warning", "message": "graph warning"}
		var raw any = []any{item}
		switch mode % 9 {
		case 6:
			raw = value
		case 7:
			delete(item, "severity")
		case 8:
			item["severity"], item["Severity"] = "error", value
		default:
			item[[]string{"severity", "Severity", "rule", "message", "source", "chain"}[mode%9]] = value
		}
		model := maps.Clone(snapshot)
		model["diagnostics"] = raw
		before, _ := json.Marshal(raw)
		got := typeScriptGraphDiagnostics(model)
		after, _ := json.Marshal(raw)
		if !bytes.Equal(before, after) || !reflect.DeepEqual(got, typeScriptGraphDiagnostics(model)) {
			t.Fatal("native check changed its input or gave unstable diagnostics")
		}
		valid := fullmodel.Validate(model) == nil
		if !valid && len(got) == 0 {
			t.Fatal("native check accepted diagnostics rejected by the public application schema")
		}
		if !valid {
			return
		}
		count := 0
		for _, row := range raw.([]any) {
			if row.(map[string]any)["severity"] == "error" {
				count++
			}
		}
		if len(got) != count {
			t.Fatalf("lost or fabricated graph errors: got %d, want %d", len(got), count)
		}
	})
}

func TestBaselineContainers(t *testing.T) {
	for _, seed := range snapshotSeeds(t) {
		doc := string(seed)
		valid := `{"path":"orders","model":` + doc + `}`
		wrap := func(service string) []byte { return []byte(`{"version":1,"services":[` + service + `]}`) }
		for _, bad := range []string{
			`{"path":"x","Path":"orders","model":` + doc + `}`,
			`{"path":"x","\u0070ath":"orders","model":` + doc + `}`,
			`{"path":"x","MODEL":` + doc + `}`,
			`{"path":"C:orders","model":` + doc + `}`,
			`{"path":"dir\\orders","model":` + doc + `}`,
			`{"path":"dir\u0000orders","model":` + doc + `}`,
			valid + "," + valid,
			valid + `,{"path":"other","model":` + doc + `}`,
		} {
			if _, err := decodeWorkspaceBaseline(wrap(bad)); err == nil {
				t.Fatal("accepted invalid workspace service envelope")
			}
		}
		good := wrap(valid)
		if _, err := decodeWorkspaceBaseline(good); err != nil {
			t.Fatal(err)
		}
		for _, bad := range [][]byte{
			bytes.Replace(good, []byte(`"version":1`), []byte(`"version":0,"Version":1`), 1),
			append(good, []byte(" {}")...),
		} {
			if _, err := decodeWorkspaceBaseline(bad); err == nil {
				t.Fatal("accepted ambiguous workspace document")
			}
		}
	}
}

// Insert raw JSON in a real IR document, so mutations reach both the wire
// reader and semantic validator. Workspace and standalone readers must agree.
// A staged inspection also requires the expected application identity.
func FuzzSnapshotBoundary(f *testing.F) {
	seeds := snapshotSeeds(f)
	for _, seed := range []struct {
		mode  byte
		value string
	}{
		{0, `"checkout"`}, {1, `"checkout","name":"other"`}, {2, `9007199254740993.0`},
		{3, `1.0000000000000001`}, {4, `["storage","storage"]`}, {5, `["links"]`},
		{6, `true`}, {7, `false`}, {8, `"\ud800"`}, {9, `null`},
	} {
		f.Add(seed.mode, []byte(seed.value))
	}
	f.Fuzz(func(t *testing.T, mode byte, value []byte) {
		if len(value) > 4096 {
			return
		}
		targets := []string{`"name": "checkout"`, `"min": 1`, `"incomplete": [
    "links"
  ]`, `"optional": false`}
		target := []byte(targets[int(mode>>1)%len(targets)])
		key := target[:bytes.IndexByte(target, ':')+1]
		seed := seeds[mode%2]
		if !bytes.Contains(seed, target) {
			t.Fatalf("stale mutation target %s", target)
		}
		data := bytes.Replace(seed, target, bytes.Join([][]byte{key, value}, nil), 1)
		model, err := decodeBaseline(data)
		language := []string{"go", "typescript"}[mode%2]
		candidate, candidateErr := decodeInspection(data, "checkout", language)
		expected := err == nil && model["name"] == "checkout" && model["language"] == language
		if (candidateErr == nil) != expected || expected && !reflect.DeepEqual(candidate, model) {
			t.Fatalf("staged inspection disagrees with validated identity: %v / %v", err, candidateErr)
		}
		wrapped := bytes.Join([][]byte{[]byte(`{"version":1,"services":[{"path":"demo","model":`), data, []byte(`}]}`)}, nil)
		ws, wsErr := decodeWorkspaceBaseline(wrapped)
		if (err == nil) != (wsErr == nil) {
			t.Fatalf("snapshot and workspace disagree: %v, %v", err, wsErr)
		}
		if err != nil {
			return
		}
		if !reflect.DeepEqual(ws.Services[0].Model, model) {
			t.Fatal("workspace changed the application model")
		}
		encoded, err := json.Marshal(model)
		if err != nil {
			t.Fatal(err)
		}
		next, err := decodeBaseline(encoded)
		if err != nil || !reflect.DeepEqual(model, next) {
			t.Fatalf("accepted snapshot did not round trip: %v", err)
		}
		if diff := modelquery.Compare(model, next); diff.Breaking || len(diff.Changes) != 0 {
			t.Fatalf("non-empty self-diff: %+v", diff)
		}
		if diff := modelquery.CompareWorkspaces(ws, ws); diff.Breaking || len(diff.Changes) != 0 {
			t.Fatalf("non-empty workspace self-diff: %+v", diff)
		}
	})
}
