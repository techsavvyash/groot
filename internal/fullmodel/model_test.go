package fullmodel

import (
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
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

func TestNormalizeNumbersPreservesDecimalValue(t *testing.T) {
	for _, token := range []string{"0", "-2", "0.1", "1.0", "1e3", "1e0", "9007199254740993.0", "9223372036854775807", "10000000000000000000"} {
		var input map[string]any
		decoder := json.NewDecoder(strings.NewReader(`{"value":` + token + `}`))
		decoder.UseNumber()
		if err := decoder.Decode(&input); err != nil {
			t.Fatal(err)
		}
		normalized, err := Normalize(input)
		if err != nil {
			t.Errorf("%s rejected: %v", token, err)
			continue
		}
		if token == "1.0" || token == "1e0" || token == "9007199254740993.0" {
			if _, ok := normalized["value"].(int64); !ok {
				t.Errorf("%s should normalize to int64, got %T", token, normalized["value"])
			}
		}
		again, err := Normalize(normalized)
		if err != nil || !reflect.DeepEqual(normalized, again) {
			t.Errorf("%s changed after second normalization: %v", token, err)
		}
		switch normalized["value"].(type) {
		case int64, float64:
		default:
			t.Errorf("%s produced %T", token, normalized["value"])
		}
	}
	for _, token := range []string{"9223372036854775808", "1.0000000000000001", "1e999", "1e-999", "1e99999999999999999999999999999999999999999999"} {
		var input map[string]any
		decoder := json.NewDecoder(strings.NewReader(`{"value":` + token + `}`))
		decoder.UseNumber()
		if err := decoder.Decode(&input); err != nil {
			t.Fatal(err)
		}
		if _, err := Normalize(input); err == nil {
			t.Errorf("%s accepted despite losing value", token)
		}
	}
}

func TestWorkflowMissingCompensationDiagnosticStable(t *testing.T) {
	workflow := row{"steps": []any{
		row{"id": "step:b", "kind": "invoke", "compensateWith": "step:missing-b"},
		row{"id": "step:a", "kind": "invoke", "compensateWith": "step:missing-a"},
	}, "edges": []any{}}
	for i := 0; i < 50; i++ {
		if err := validateWorkflow(workflow); err == nil || err.Error() != "unknown compensation step step:missing-a" {
			t.Fatalf("unexpected diagnostic: %v", err)
		}
	}
}

func TestRequirementAndAtomicReferences(t *testing.T) {
	data, err := os.ReadFile(filepath.Join("..", "..", "tests", "model", "go.json"))
	if err != nil {
		t.Fatal(err)
	}
	fixture := func() row {
		var m row
		if err := json.Unmarshal(data, &m); err != nil {
			t.Fatal(err)
		}
		return m
	}
	t.Run("missing binding requires incomplete evidence", func(t *testing.T) {
		m := fixture()
		m["bindings"] = []any{}
		if err := Validate(m); err == nil || !strings.Contains(err.Error(), "missing binding") {
			t.Fatalf("missing binding accepted: %v", err)
		}
		m["incomplete"] = append(m["incomplete"].([]any), "bindings")
		if err := Validate(m); err != nil {
			t.Fatalf("incomplete binding rejected: %v", err)
		}
		m = fixture()
		m["bindings"] = []any{}
		diagnostic := row{"rule": "unresolved", "severity": "error", "message": "missing provider", "entityId": "module:payments"}
		m["diagnostics"] = []any{diagnostic}
		if err := Validate(m); err == nil || !strings.Contains(err.Error(), "missing binding") {
			t.Fatalf("unrelated diagnostic concealed missing binding: %v", err)
		}
		diagnostic["entityId"] = rows(m, "requirements")[0]["id"]
		if err := Validate(m); err != nil {
			t.Fatalf("error evidence rejected: %v", err)
		}
	})
	t.Run("consumer must support requirements", func(t *testing.T) {
		m := fixture()
		rows(m, "requirements")[0]["consumerId"] = "module:payments"
		if err := Validate(m); err == nil || !strings.Contains(err.Error(), "invalid requirement consumer") {
			t.Fatalf("module consumer accepted: %v", err)
		}
	})
	t.Run("atomic references must exist and be compatible", func(t *testing.T) {
		for _, id := range []string{"storage:payments/none", "storage:payments/journal", "host:http"} {
			m := fixture()
			rows(m, "storage")[0]["atomicWith"] = []any{id}
			if err := Validate(m); err == nil || !strings.Contains(err.Error(), "invalid atomicWith") {
				t.Errorf("atomicWith %s accepted: %v", id, err)
			}
		}
		m := fixture()
		rows(m, "storage")[0]["atomicWith"] = []any{text(rows(m, "operations")[0], "id")}
		if err := Validate(m); err != nil {
			t.Fatalf("valid operation reference rejected: %v", err)
		}
	})
}

func TestDecimalConstraintEquality(t *testing.T) {
	for _, invalid := range []row{{"min": "bad-number"}, {"max": "1/2"}, {"min": 0, "max": "0x10"}} {
		if err := validateTypeConstraints(invalid); err == nil {
			t.Errorf("invalid decimal bounds accepted: %v", invalid)
		}
	}
	if err := validateTypeConstraints(row{"min": 0.1, "max": "0.1"}); err != nil {
		t.Fatalf("equal JSON decimal constraints rejected: %v", err)
	}
	if err := validateTypeConstraints(row{"min": 0.2, "max": "0.1"}); err == nil {
		t.Fatal("inverted constraints accepted")
	}
}

func TestPortMethodOverloadsAndDuplicates(t *testing.T) {
	data, err := os.ReadFile(filepath.Join("..", "..", "tests", "model", "go.json"))
	if err != nil {
		t.Fatal(err)
	}
	var model row
	if err := json.Unmarshal(data, &model); err != nil {
		t.Fatal(err)
	}
	typ := text(rows(model, "types")[0], "id")
	method := row{"name": "run", "inputs": []any{}, "outputs": []any{}}
	overload := row{"name": "run", "inputs": []any{typ}, "outputs": []any{}}
	port := rows(model, "ports")[0]
	port["methods"] = []any{method, overload}
	if err := Validate(model); err != nil {
		t.Fatalf("valid overload rejected: %v", err)
	}
	port["methods"] = append(port["methods"].([]any), row{"name": "run", "inputs": []any{}, "outputs": []any{}, "errorIds": []any{}})
	if err := Validate(model); err == nil || !strings.Contains(err.Error(), "duplicate method signature") {
		t.Fatalf("duplicate signature accepted: %v", err)
	}
}

func TestBuildRejectsMismatchedSnapshotIdentity(t *testing.T) {
	root := t.TempDir()
	for _, doc := range []row{
		{"irVersion": "1.0", "language": "typescript", "modules": []any{}},
		{"irVersion": "3.0"}, {"language": "go"}, {"name": "other"},
		{"language": nil}, {"irVersion": []any{"2.0"}}, {"configuration": nil},
		{"configuration": []any{row{"key": "app.conflict", "type": "bool", "default": true, "lifecycle": "startup"}}},
	} {
		if _, err := Build(root, "orders", "typescript", doc, nil); err == nil || !strings.Contains(err.Error(), "conflicting") {
			t.Fatalf("conflicting header %v was relabeled: %v", doc, err)
		}
	}
	for _, doc := range []row{{}, {"name": "orders", "irVersion": "2.0", "language": "typescript", "configuration": []any{}}} {
		if _, err := Build(root, "orders", "typescript", doc, nil); err != nil {
			t.Fatalf("matching or omitted header: %v", err)
		}
	}
	for _, section := range sections {
		if _, err := Build(root, "orders", "typescript", row{section: nil}, nil); err == nil {
			t.Fatalf("treated explicit null as missing %s", section)
		}
	}
}

func TestIRFaultDetailContract(t *testing.T) {
	data, err := os.ReadFile(filepath.Join("..", "..", "tests", "model", "go.json"))
	if err != nil {
		t.Fatal(err)
	}
	var fixture row
	if err := json.Unmarshal(data, &fixture); err != nil {
		t.Fatal(err)
	}
	entry := rows(fixture, "errors")[0]
	entry["details"] = row{"limit": "integer", "currency": "string", "rate": "number", "active": "boolean"}
	if err := Validate(fixture); err != nil {
		t.Fatalf("valid scalar details rejected: %v", err)
	}
	oversized := row{}
	for _, letter := range "abcdefghijklmnopq" {
		oversized[string(letter)] = "string"
	}
	for _, invalid := range []any{nil, row{}, oversized, "integer", row{"user.name": "string"}, row{"__proto__": "number"}, row{"valid": "object"}, row{"limit": 123}, row{"limit": nil}} {
		entry["details"] = invalid
		if err := Validate(fixture); err == nil {
			t.Errorf("accepted invalid detail shape %#v", invalid)
		}
	}
}
