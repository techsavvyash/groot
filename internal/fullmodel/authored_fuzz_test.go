package fullmodel

import (
	"encoding/json"
	"fmt"
	"reflect"
	"strings"
	"testing"

	"github.com/techsavvyash/groot/internal/irjson"
)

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
