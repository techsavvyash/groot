package fullmodel

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/techsavvyash/groot/runtimes/go/config"
)

func guardOp(op string, args ...any) row {
	return row{"kind": "op", "op": op, "args": args}
}

func TestAuthoredWorkflowGuard(t *testing.T) {
	data, err := os.ReadFile("../../tests/model/go.json")
	if err != nil {
		t.Fatal(err)
	}
	var native row
	if err := json.Unmarshal(data, &native); err != nil {
		t.Fatal(err)
	}
	workflow := rows(native, "workflows")[0]
	delete(native, "workflows")
	delete(workflow, "source")
	for _, step := range rows(workflow, "steps") {
		delete(step, "source")
	}
	root := t.TempDir()
	dir := filepath.Join(root, "internal", "payments")
	if err := os.MkdirAll(dir, 0755); err != nil {
		t.Fatal(err)
	}
	write := func() {
		t.Helper()
		authored, err := json.Marshal(row{"version": 2, "workflows": []any{workflow}})
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, "groot.model.yaml"), authored, 0600); err != nil {
			t.Fatal(err)
		}
	}
	edges := rows(workflow, "edges")
	edges[0]["on"] = "condition"
	edges[0]["guard"] = guardOp("lte", row{"kind": "field", "path": "amount"}, row{"kind": "config", "key": "payments.max_amount"})
	var declarations struct{ Configuration []config.Definition }
	if err := json.Unmarshal(data, &declarations); err != nil {
		t.Fatal(err)
	}
	definitions := declarations.Configuration
	write()
	model, err := Build(root, "checkout", "go", native, definitions)
	if err != nil {
		t.Fatal(err)
	}
	edge := rows(rows(model, "workflows")[0], "edges")[0]
	if edge["guard"] != nil || edge["condition"] != `(input.amount <= config("payments.max_amount"))` {
		t.Fatalf("guard not lowered: %v", edge)
	}
	edges[0]["condition"] = "legacy condition"
	write()
	if _, err := Build(root, "checkout", "go", native, definitions); err == nil || !strings.Contains(err.Error(), "no condition sibling") {
		t.Fatalf("guard accepted with legacy condition: %v", err)
	}
	delete(edges[0], "condition")

	workflow["edges"] = append(workflow["edges"].([]any), row{"from": "step:charge/save", "to": "step:charge/end", "on": "condition", "guard": row{"kind": "literal", "value": false}})
	write()
	if _, err := Build(root, "checkout", "go", native, definitions); err == nil || !strings.Contains(err.Error(), "transaction") {
		t.Fatalf("guard pruned invalid transactional branch: %v", err)
	}
}

func TestWorkflowGuardValidation(t *testing.T) {
	secret := row{"kind": "config", "key": "test.secret"}
	literal := func(value any) row { return row{"kind": "literal", "value": value} }
	list := func(items ...any) row { return row{"kind": "list", "items": items} }
	deep := literal(true)
	for i := 0; i < 16; i++ {
		deep = guardOp("not", deep)
	}
	var wide any = literal(true)
	for i := 0; i < 7; i++ {
		wide = guardOp("and", wide, wide)
	}
	for name, expression := range map[string]any{
		"secret":             guardOp("eq", secret, literal("private")),
		"unavailable input":  row{"kind": "field", "path": "amount"},
		"invalid field path": row{"kind": "field", "path": "amount[0]"},
		"mixed list":         guardOp("contains", list(literal("x"), literal(true)), literal("x")),
		"unknown operator":   guardOp("match", literal("x"), literal("x")),
		"invalid arity":      guardOp("if", literal(true), literal(true)),
		"extra field":        row{"kind": "literal", "value": true, "extra": true},
		"fractional literal": literal(1.5),
		"excess depth":       deep,
		"excess nodes":       wide,
	} {
		t.Run(name, func(t *testing.T) {
			parser := guardReader{keys: map[string]row{"test.secret": {"type": "string", "sensitive": true, "default": "private"}}}
			if _, err := parser.read(expression, 1); err == nil || strings.Contains(err.Error(), "private") {
				t.Fatalf("expected safe validation error: %v", err)
			}
		})
	}
	parser := guardReader{}
	value, err := parser.read(guardOp("contains", list(literal("one"), literal("two")), literal("one")), 1)
	if err != nil || value.kind != "bool" || value.expression != `(contains(["one", "two"], "one"))` {
		t.Fatalf("valid list membership: %+v %v", value, err)
	}
}

func TestGuardFieldFollowsNestedRecordAliases(t *testing.T) {
	reader := guardReader{input: "input", types: map[string]row{
		"input":   {"kind": "record", "fields": []any{row{"name": "invoice", "typeId": "alias"}}},
		"alias":   {"kind": "alias", "baseTypeId": "invoice"},
		"invoice": {"kind": "record", "fields": []any{row{"name": "amount", "typeId": "number"}}},
		"number":  {"kind": "scalar", "representation": "int64"},
	}}
	got, err := reader.read(row{"kind": "field", "path": "invoice.amount"}, 1)
	if err != nil || got.expression != "input.invoice.amount" || got.kind != "number" {
		t.Fatalf("nested aliased input field lost: %+v %v", got, err)
	}
}
