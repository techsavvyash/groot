package modelquery

import (
	"fmt"
	"reflect"
	"strings"
	"testing"
)

func TestAnalysisEvidence(t *testing.T) {
	before, after := architectureFixture(t), architectureFixture(t)
	after["incomplete"] = []any{"links", "storage"}
	d := Record{"rule": "GRT101", "severity": "error", "message": "private detail", "entityId": "operation:payments/charge"}
	after["diagnostics"] = []any{d}
	diff := Compare(before, after)
	if !diff.Breaking || len(diff.Changes) != 2 || strings.Contains(fmt.Sprint(diff), "private detail") {
		t.Fatalf("lost analysis evidence: %+v", diff)
	}
	requireArchitectureChange(t, diff.Changes, "analysis", "storage", "became incomplete", true)
	requireArchitectureChange(t, diff.Changes, "analysis", "GRT101/operation:payments/charge", "error diagnostic", true)
	if restored := Compare(after, before); restored.Breaking || len(restored.Changes) != 2 {
		t.Fatalf("restoring coverage must remain compatible: %+v", restored)
	}
	after["incomplete"] = []any{"links"}
	d["severity"] = "warning"
	if warning := Compare(before, after); warning.Breaking || len(warning.Changes) != 1 {
		t.Fatalf("warning treated as a lost guarantee: %+v", warning)
	}
	before["diagnostics"] = []any{Record{"rule": "GRT101", "severity": "warning", "message": "different", "entityId": d["entityId"]}}
	if got := Compare(before, after); len(got.Changes) != 0 {
		t.Fatalf("diagnostic message churn changed compatibility: %+v", got)
	}
}

func TestDiffTracksDeclaredBehaviorAndStorageVersions(t *testing.T) {
	before, after := architectureFixture(t), architectureFixture(t)
	op := Rows(after, "operations")[0]
	op["kind"] = "query"
	op["portIds"] = []any{}
	Rows(Rows(after, "storage")[0], "implementations")[1]["schemaVersion"] = "2"
	got := Compare(before, after)
	if got.Breaking {
		t.Fatalf("declaration changes alone do not prove a wire incompatibility: %+v", got)
	}
	requireArchitectureChange(t, got.Changes, "behavior", Text(op, "id"), "operation kind", false)
	requireArchitectureChange(t, got.Changes, "architecture", Text(op, "id"), "operation ports", false)
	requireArchitectureChange(t, got.Changes, "storage", "storage:payments/journal", "schemaVersion", false)
}

func TestDiffDecimalEquivalenceAndDirection(t *testing.T) {
	model := func(min any) Record {
		return Record{"tools": []any{Record{"id": "tool:orders/read", "inputTypeId": "type:orders/Price"}},
			"types": []any{Record{"id": "type:orders/Price", "kind": "scalar", "constraints": Record{"min": min}}}}
	}
	if got := Compare(model(0.1), model("1e-1")); !reflect.DeepEqual(got, Diff{Changes: []Difference{}}) {
		t.Fatalf("same decimal written differently: %+v", got)
	}
	for _, bounds := range [][2]any{{0.1, "0.10000000000000001"}, {"1e9999999999", "2e9999999999"}, {int64(9007199254740992), "9007199254740993"}} {
		if !Compare(model(bounds[0]), model(bounds[1])).Breaking || Compare(model(bounds[1]), model(bounds[0])).Breaking {
			t.Fatalf("lost precision for bounds %v", bounds)
		}
	}
}
