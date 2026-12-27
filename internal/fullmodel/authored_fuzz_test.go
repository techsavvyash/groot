package fullmodel

import (
	"bytes"
	"encoding/json"
	"fmt"
	"reflect"
	"strings"
	"testing"

	"github.com/techsavvyash/groot/internal/irjson"
)

// Fuzz whole module declarations and fragments inside otherwise valid
// documents. Exercise the YAML reader, ownership checks and enrichment
// without needing a checkout or writing every mutation to disk.
func FuzzAuthoredDocument(f *testing.F) {
	for _, seed := range []struct {
		mode byte
		data string
	}{
		{0, "version: 2\n"},
		{0, "version: 2\ncovers: [events]\nevents: []\n"},
		{0, "version: 2\nversion: 2\n"}, {0, "version: 2\n---\n{}"},
		{0, "version: 2\ntypes: &t []\nevents: *t"},
		{1, "[]"}, {1, "[{id: type:shop/A, moduleId: module:shop, space: domain, kind: scalar}]"},
		{2, "timeoutMs: 42"}, {2, "moduleId: module:foreign"}, {2, "source: {line: 4}"},
		{3, "[storage, workflows]"}, {3, "[events, events]"},
		{4, "fields: [{name: total, typeId: type:shop/A, optional: true, nullable: false}]"},
	} {
		f.Add(seed.mode, []byte(seed.data))
	}
	f.Fuzz(func(t *testing.T, mode byte, data []byte) {
		if len(data) > 8192 {
			return
		}
		switch mode % 5 {
		case 1:
			data = append([]byte("version: 2\ntypes: "), data...)
		case 2:
			data = append([]byte("version: 2\noperations:\n  - id: operation:shop/pay\n    "), data...)
		case 3:
			data = append([]byte("version: 2\nstorage: []\nworkflows: []\ncovers: "), data...)
		case 4:
			data = append([]byte("version: 2\ntypes:\n  - id: type:shop/A\n    moduleId: module:shop\n    space: domain\n    kind: record\n    "), data...)
		}
		const path = "internal/shop/groot.model.yaml"
		merge := func(input []byte) ([]byte, error) {
			model := row{
				"modules":    []any{row{"id": "module:shop", "evidence": "native"}},
				"operations": []any{row{"id": "operation:shop/pay", "moduleId": "module:shop", "kind": "operation", "evidence": "native"}},
			}
			missing := map[string]bool{}
			for _, section := range authoredSections {
				if model[section] == nil {
					model[section] = []any{}
					missing[section] = true
				}
			}
			coverage := coverageClaims{}
			if err := mergeAuthored(model, input, path, "shop", missing, coverage); err != nil {
				return nil, err
			}
			op := rows(model, "operations")[0]
			if op["moduleId"] != "module:shop" || op["evidence"] != "native" || op["source"] != nil {
				t.Fatal("authored data changed the native operation's owner or evidence")
			}
			return canonical(t, []any{model, missing, coverage}), nil
		}
		first, err := merge(data)
		again, nextErr := merge(data)
		if errorText(err) != errorText(nextErr) || !bytes.Equal(first, again) {
			t.Fatal("authored model merge was nondeterministic")
		}
		if err == nil {
			second := bytes.Join([][]byte{data, []byte("\n---\nversion: 2\n")}, nil)
			if _, err := merge(second); err == nil {
				t.Fatal("accepted an appended YAML document")
			}
		}
	})
}

func authoredBound(token string) (any, error) {
	doc := `version: 2
types:
  - id: type:shop/Amount
    moduleId: module:shop
    space: domain
    kind: scalar
    constraints: {min: ` + token + `}
`
	model := row{"types": []any{}}
	if err := mergeAuthored(model, []byte(doc), "internal/shop/groot.model.yaml", "shop", map[string]bool{}, coverageClaims{}); err != nil {
		return nil, err
	}
	normalized, err := Normalize(model)
	if err != nil {
		return nil, err
	}
	return rows(normalized, "types")[0]["constraints"].(row)["min"], nil
}

func TestAuthoredDecimalPrecision(t *testing.T) {
	for _, c := range []struct {
		token string
		want  any
	}{
		{"9007199254740993.0", int64(9007199254740993)},
		{"-9223372036854775808.0", int64(-9223372036854775808)},
		{"0.1", 0.1}, {"1.2e1", int64(12)}, {".5", 0.5},
		{"1_000.0", int64(1000)}, {"'0.10000000000000001'", "0.10000000000000001"},
	} {
		got, err := authoredBound(c.token)
		if err != nil || !reflect.DeepEqual(got, c.want) {
			t.Errorf("%s: got %v (%T), %v; expected %v (%T)", c.token, got, got, err, c.want, c.want)
		}
	}
	for _, input := range []string{"1e999", "1e-500", "0.10000000000000001", "1.0000000000000001", ".nan", ".inf"} {
		if value, err := authoredBound(input); err == nil {
			t.Errorf("lossy %s accepted as %v", input, value)
		}
	}
}

func FuzzAuthoredDecimals(f *testing.F) {
	f.Add(int64(9007199254740993), int16(0))
	f.Add(int64(-1), int16(-500))
	f.Add(int64(10000000000000001), int16(-17))
	f.Add(int64(123), int16(-2))
	f.Fuzz(func(t *testing.T, mantissa int64, scale int16) {
		token := fmt.Sprintf("%d.0e%d", mantissa, scale)
		want, err := irjson.NormalizeNumber(json.Number(token))
		got, actual := authoredBound(token)
		if (err == nil) != (actual == nil) || err == nil && !reflect.DeepEqual(want, got) {
			t.Fatalf("%s: JSON=%v (%v), YAML=%v (%v)", token, want, err, got, actual)
		}
		quoted, err := authoredBound("'" + token + "'")
		if err != nil || quoted != token {
			t.Fatalf("quoted decimal %s changed: %v, %v", token, quoted, err)
		}
	})
}

func TestAuthoredYAMLGuards(t *testing.T) {
	for _, bad := range []string{"version: 2\nversion: 2\n", "version: 2\ntypes: &a []", "version: 2\ntypes: !!str []",
		"version: 2\ntypes: " + strings.Repeat("[", 300) + strings.Repeat("]", 300)} {
		if err := mergeAuthored(row{"types": []any{}}, []byte(bad), "test", "shop", map[string]bool{}, coverageClaims{}); err == nil {
			t.Errorf("invalid YAML accepted: %.36s", bad)
		}
	}
}
