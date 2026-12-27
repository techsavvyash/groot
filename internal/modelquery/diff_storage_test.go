package modelquery

import (
	"encoding/json"
	"os"
	"slices"
	"strings"
	"testing"
)

func TestStorageCompatibility(t *testing.T) {
	data, err := os.ReadFile("../../tests/model/go.json")
	if err != nil {
		t.Fatal(err)
	}
	read := func() Record {
		var model Record
		if err := json.Unmarshal(data, &model); err != nil {
			t.Fatal(err)
		}
		return model
	}
	base := read()
	for _, tc := range []struct {
		name     string
		change   func(column, row, logical, migration Record)
		want     string
		breaking bool
	}{
		{"physical scalar", func(column, _, _, _ Record) { column["representation"] = "INTEGER" }, "Column representation", true},
		{"nested logical scalar", func(_, _, logical, _ Record) { logical["representation"] = "int32" }, "Amount representation", true},
		{"destructive reclassification", func(_, _, _, migration Record) { migration["destructive"] = true }, "became destructive 001", true},
		{"metadata only", func(column, row, _, migration Record) {
			column["source"] = Record{"file": "new.go", "line": 9}
			Rows(row, "fields")[0]["source"] = Record{"file": "new.go", "line": 10}
			migration["source"] = Record{"file": "other.sql", "line": 2}
		}, "", false},
		{"optional column", func(_, row, _, _ Record) {
			row["fields"] = append(row["fields"].([]any), Record{"name": "memo", "typeId": "type:payments/Column", "nullable": true, "optional": true})
		}, "Row.memo", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			changed := read()
			index := Build(changed).Items
			implementation := Rows(index["storage:payments/journal"], "implementations")[1]
			tc.change(index["type:payments/Column"], index["type:payments/Row"], index["type:payments/Amount"], Rows(implementation, "migrations")[0])
			diff := Compare(base, changed)
			if diff.Breaking != tc.breaking || tc.want == "" && len(diff.Changes) != 0 || tc.want != "" &&
				!slices.ContainsFunc(diff.Changes, func(change Difference) bool {
					return change.Section == "storage" && change.ID == "storage:payments/journal" && strings.Contains(change.Change, tc.want) && change.Breaking == tc.breaking
				}) {
				t.Fatalf("unexpected storage diff: %+v", diff)
			}
		})
	}
}

func TestStorageTypeCycle(t *testing.T) {
	build := func(representation string) Record {
		return Record{"types": []any{
			Record{"id": "type:store/row", "kind": "record", "fields": []any{Record{"name": "next", "typeId": "type:store/link"}}},
			Record{"id": "type:store/link", "kind": "reference", "baseTypeId": "type:store/row", "representation": representation},
		}, "storage": []any{Record{"id": "storage:store/tree", "recordTypeId": "type:store/row"}}}
	}
	diff := Compare(build("a"), build("b"))
	if !diff.Breaking || len(diff.Changes) != 1 || diff.Changes[0].Section != "storage" {
		t.Fatalf("cycle did not yield one storage change: %+v", diff)
	}
}
