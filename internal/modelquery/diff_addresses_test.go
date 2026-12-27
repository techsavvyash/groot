package modelquery

import (
	"encoding/json"
	"os"
	"strings"
	"testing"
)

func TestCompareAddressDefaults(t *testing.T) {
	data, err := os.ReadFile("../../tests/model/go.json")
	if err != nil {
		t.Fatal(err)
	}
	fixture := func() Record {
		var model Record
		if err := json.Unmarshal(data, &model); err != nil {
			t.Fatal(err)
		}
		return model
	}
	before := fixture()
	changes := func(after Record) []Difference {
		var result []Difference
		for _, change := range Compare(before, after).Changes {
			if change.Section == "wire" {
				result = append(result, change)
			}
		}
		return result
	}
	findConfig := func(model Record, key string) Record {
		for _, item := range Rows(model, "configuration") {
			if Text(item, "key") == key {
				return item
			}
		}
		t.Fatal("missing config", key)
		return nil
	}
	t.Run("route changed", func(t *testing.T) {
		after := fixture()
		findConfig(after, "payments.route_prefix")["default"] = "/v2"
		got := changes(after)
		if len(got) != 1 || got[0].ID != "route:payments/charge" || !got[0].Breaking || strings.Contains(got[0].Change, "/v2") {
			t.Fatal(got)
		}
	})
	t.Run("default withdrawn", func(t *testing.T) {
		after := fixture()
		delete(findConfig(after, "payments.route_prefix"), "default")
		got := changes(after)
		if len(got) != 1 || !got[0].Breaking {
			t.Fatal(got)
		}
	})
	t.Run("unchanged", func(t *testing.T) {
		if got := changes(fixture()); len(got) != 0 {
			t.Fatal(got)
		}
	})
	t.Run("tool and equivalent concat", func(t *testing.T) {
		expression := Record{"kind": "concat", "parts": []any{Record{"kind": "config", "key": "payments.part_a"}, Record{"kind": "config", "key": "payments.part_b"}}}
		Rows(before, "tools")[0]["name"] = expression
		before["configuration"] = append(before["configuration"].([]any), Record{"key": "payments.part_a", "type": "string", "lifecycle": "startup", "default": "pay"}, Record{"key": "payments.part_b", "type": "string", "lifecycle": "startup", "default": "ments"})
		encoded, err := json.Marshal(before)
		if err != nil {
			t.Fatal(err)
		}
		var after Record
		if err := json.Unmarshal(encoded, &after); err != nil {
			t.Fatal(err)
		}
		findConfig(after, "payments.part_a")["default"] = "pa"
		findConfig(after, "payments.part_b")["default"] = "yments"
		if got := changes(after); len(got) != 0 {
			t.Fatal(got)
		}
		findConfig(after, "payments.part_b")["default"] = "yment"
		if got := changes(after); len(got) != 1 || got[0].ID != "tool:payments/charge" || !got[0].Breaking {
			t.Fatal(got)
		}
	})
}
