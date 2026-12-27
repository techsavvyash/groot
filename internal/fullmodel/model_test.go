package fullmodel

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestPublishedIRFixtures(t *testing.T) {
	for _, lang := range []string{"go", "typescript"} {
		t.Run(lang, func(t *testing.T) {
			data, err := os.ReadFile(filepath.Join("..", "..", "tests", "model", lang+".json"))
			if err != nil {
				t.Fatal(err)
			}
			var fixture row
			if err := json.Unmarshal(data, &fixture); err != nil {
				t.Fatal(err)
			}
			if err := Validate(fixture); err != nil {
				t.Fatal(err)
			}
		})
	}
}

func TestWorkflowValidation(t *testing.T) {
	makeWorkflow := func(last string) row {
		return row{
			"steps": []any{
				row{"id": "step:begin", "kind": "begin", "transaction": "checkout"},
				row{"id": "step:commit", "kind": "commit", "transaction": "checkout"},
				row{"id": "step:publish", "kind": "publish", "transaction": "checkout"},
			},
			"edges": []any{
				row{"from": "step:begin", "to": last},
				row{"from": "step:commit", "to": "step:publish"},
			},
		}
	}
	if err := validateWorkflow(makeWorkflow("step:commit")); err != nil {
		t.Fatal(err)
	}
	tests := []struct{ to, diagnostic string }{
		{"step:missing", "unknown workflow edge"},
		{"step:publish", "before"},
		{"step:begin", "cycle"},
	}
	for _, test := range tests {
		if err := validateWorkflow(makeWorkflow(test.to)); err == nil || !strings.Contains(err.Error(), test.diagnostic) {
			t.Errorf("workflow edge %s: %v", test.to, err)
		}
	}
}

func TestCompleteTransactionAllIncomingPaths(t *testing.T) {
	for _, action := range []string{"read", "write", "enqueue"} {
		t.Run(action, func(t *testing.T) {
			work := row{"id": "step:work", "kind": action, "transaction": "order"}
			edge := row{"from": "step:open", "to": "step:work"}
			workflow := row{"complete": true, "steps": []any{
				row{"id": "step:open", "kind": "begin", "transaction": "order"},
				work, row{"id": "step:save", "kind": "commit", "transaction": "order"},
			}, "edges": []any{edge, row{"from": "step:work", "to": "step:save"}}}
			if err := validateWorkflow(workflow); err != nil {
				t.Fatal(err)
			}
			for _, on := range []string{"failure", "timeout"} {
				edge["on"] = on
				if err := validateWorkflow(workflow); err == nil || !strings.Contains(err.Error(), "requires active") {
					t.Fatalf("transaction opened on %s: %v", on, err)
				}
			}
			delete(edge, "on")
			workflow["steps"] = append(workflow["steps"].([]any), row{"id": "step:skip", "kind": "start"})
			workflow["edges"] = append(workflow["edges"].([]any), row{"from": "step:skip", "to": "step:work"})
			if err := validateWorkflow(workflow); err == nil || !strings.Contains(err.Error(), "requires active") {
				t.Fatalf("accepted a path bypassing begin: %v", err)
			}
			incomplete := row{"complete": false, "evidence": "inferred", "steps": []any{work}}
			if err := validateWorkflow(incomplete); err != nil {
				t.Fatalf("partial evidence must remain usable: %v", err)
			}
			incomplete["complete"] = true
			if err := validateWorkflow(incomplete); err == nil || !strings.Contains(err.Error(), "inferred") {
				t.Fatalf("accepted complete inferred workflow: %v", err)
			}
		})
	}
}

func TestDurationEvidence(t *testing.T) {
	data, err := os.ReadFile(filepath.Join("..", "..", "tests", "model", "go.json"))
	if err != nil {
		t.Fatal(err)
	}
	var model row
	if err := json.Unmarshal(data, &model); err != nil {
		t.Fatal(err)
	}
	duration := rows(model, "telemetry")[0]
	duration["unit"] = "ms"
	if err := Validate(model); err == nil {
		t.Fatal("accepted milliseconds for the standard histogram")
	}
	duration["unit"] = "s"
	duration["operationIds"] = []any{}
	if err := Validate(model); err == nil {
		t.Fatal("allowed a standard histogram to omit a registered operation")
	}
	delete(duration, "operationIds")
	projectRuntimeTelemetry(model)
	projectRuntimeTelemetry(model)
	if err := Validate(model); err != nil || len(rows(model, "telemetry")) != 2 {
		t.Fatalf("a matching declaration should yield exactly two instruments: %v", err)
	}
	span := rows(model, "telemetry")[1]
	if span["name"] != "groot.operation" || span["id"] != "telemetry:operation-span" || span["kind"] != "span" {
		t.Fatalf("wrong operation span: %v", span)
	}
	span["operationIds"] = []any{}
	if err := Validate(model); err == nil {
		t.Fatal("span omitted a registered operation")
	}

}

func TestBuildAndAuthoredModel(t *testing.T) {
	root := t.TempDir()
	dir := filepath.Join(root, "internal", "shipping")
	if err := os.MkdirAll(dir, 0755); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, "groot.model.yaml")
	const source = "version: 2\ntypes:\n  - id: type:shipping/Parcel\n    moduleId: module:shipping\n    space: domain\n    kind: scalar\n"
	if err := os.WriteFile(path, []byte(source), 0644); err != nil {
		t.Fatal(err)
	}
	native := row{"modules": []any{row{"id": "module:shipping", "imports": []any{}, "exports": []any{}}}}
	model, err := Build(root, "shipping", "go", native, nil)
	if err != nil {
		t.Fatal(err)
	}
	item := find(model["types"].([]any), "type:shipping/Parcel")
	if text(item, "evidence") != "declared" {
		t.Fatalf("missing authored type: %+v", model)
	}
}

func TestInvalidSchemaDiagnosticDoesNotEchoRawValue(t *testing.T) {
	model := map[string]any{"language": "private-canary", "irVersion": "2.0"}
	if err := Validate(model); err == nil || strings.Contains(err.Error(), "private-canary") {
		t.Fatalf("unsafe or absent validation diagnostic: %v", err)
	}
}

func TestAliasCyclesAndRecordReferences(t *testing.T) {
	model := row{
		"modules": []any{row{"id": "module:shop", "imports": []any{}, "exports": []any{}}},
		"types": []any{
			row{"id": "type:shop/A", "moduleId": "module:shop", "space": "domain", "kind": "alias", "baseTypeId": "type:shop/B"},
			row{"id": "type:shop/B", "moduleId": "module:shop", "space": "domain", "kind": "reference", "baseTypeId": "type:shop/A"},
		},
	}
	if _, err := Build(t.TempDir(), "shop", "go", model, nil); err == nil || !strings.Contains(err.Error(), "cycle") {
		t.Fatalf("alias/reference cycle was accepted: %v", err)
	}
	model["types"].([]any)[0] = row{"id": "type:shop/A", "moduleId": "module:shop", "space": "domain", "kind": "record", "fields": []any{
		row{"name": "child", "typeId": "type:shop/B", "optional": true, "nullable": true},
	}}
	if _, err := Build(t.TempDir(), "shop", "go", model, nil); err != nil {
		t.Fatalf("record recursion should remain valid: %v", err)
	}
}
