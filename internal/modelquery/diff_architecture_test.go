package modelquery

import (
	"encoding/json"
	"os"
	"slices"
	"strings"
	"testing"
)

func architectureFixture(t *testing.T) Record {
	t.Helper()
	data, err := os.ReadFile("../../tests/model/go.json")
	if err != nil {
		t.Fatal(err)
	}
	var model Record
	if err := json.Unmarshal(data, &model); err != nil {
		t.Fatal(err)
	}
	return model
}

func architectureChanges(old, next Record) []Difference {
	var changes []Difference
	compareArchitecture(func(section, id, change string, breaking bool) {
		changes = append(changes, Difference{section, id, change, breaking})
	}, Build(old), Build(next))
	return changes
}

func requireArchitectureChange(t *testing.T, changes []Difference, section, id, text string, breaking bool) {
	t.Helper()
	if !slices.ContainsFunc(changes, func(change Difference) bool {
		return change.Section == section && change.ID == id && strings.Contains(change.Change, text) && change.Breaking == breaking
	}) {
		t.Fatalf("missing %s %s %q breaking=%t in %+v", section, id, text, breaking, changes)
	}
}

func TestArchitectureFromNativeIRFixture(t *testing.T) {
	old, next := architectureFixture(t), architectureFixture(t)
	const charger = "port:payments/inbound/Charger"
	const quote = "port:payments/inbound/Quote"
	const provider = "provider:payments/Quote"
	const module = "module:payments"
	Rows(next, "modules")[0]["exports"] = []any{}
	Rows(next, "modules")[0]["imports"] = []any{"module:rates"}
	next["modules"] = append(next["modules"].([]any), Record{"id": "module:rates", "imports": []any{}, "exports": []any{}})
	next["ports"] = append(next["ports"].([]any), Record{"id": quote, "direction": "inbound", "moduleId": module})
	next["providers"] = append(next["providers"].([]any), Record{"id": provider, "moduleId": module, "constructor": "NewQuote",
		"kind": "service", "scope": "application", "portIds": []any{quote}})
	Rows(next, "providers")[0]["cleanup"] = true
	Rows(next, "bindings")[0]["targetId"] = "provider:payments/journal/postgres"
	Rows(next, "families")[0]["selectorKey"] = "payments.storage.engine"
	Rows(next, "families")[0]["candidates"] = []any{Rows(next, "families")[0]["candidates"].([]any)[1]}
	changes := Compare(old, next).Changes
	requireArchitectureChange(t, changes, "architecture", charger, "withdrew exported port", true)
	requireArchitectureChange(t, changes, "architecture", quote, "added port", false)
	requireArchitectureChange(t, changes, "architecture", provider, "added provider", false)
	requireArchitectureChange(t, changes, "architecture", module, "changed module imports", false)
	requireArchitectureChange(t, changes, "architecture", "provider:payments/Charger", "changed provider cleanup", false)
	requireArchitectureChange(t, changes, "architecture", "requirement:payments/Charger/Journal", "changed binding", false)
	requireArchitectureChange(t, changes, "architecture", "family:payments/journal", "changed provider family selector", false)
	requireArchitectureChange(t, changes, "architecture", "family:payments/journal", "removed provider candidate memory", false)
}

func TestArchitectureIgnoresSourceOrderAndGeneratedIdentityChurn(t *testing.T) {
	old, next := architectureFixture(t), architectureFixture(t)
	if got := architectureChanges(old, next); len(got) != 0 {
		t.Fatalf("identical IR differs: %+v", got)
	}
	provider := Rows(next, "providers")[0]
	provider["source"] = Record{"file": "moved/generated.go", "line": 100}
	provider["id"], provider["constructor"], provider["evidence"] = "provider:payments/GeneratedCharger", "GeneratedCharger", "generated"
	requirement := Rows(next, "requirements")[0]
	requirement["id"], requirement["consumerId"] = "requirement:payments/renamed", provider["id"]
	Rows(next, "bindings")[0]["requirementId"] = requirement["id"]
	family := Rows(next, "families")[0]
	slices.Reverse(family["portIds"].([]any))
	slices.Reverse(family["candidates"].([]any))
	slices.Reverse(next["providers"].([]any))
	workflow := Rows(next, "workflows")[0]
	slices.Reverse(workflow["steps"].([]any))
	slices.Reverse(workflow["edges"].([]any))
	for _, step := range Rows(workflow, "steps") {
		step["source"] = Record{"file": "moved/workflow.yaml", "line": 99}
	}
	if got := architectureChanges(old, next); len(got) != 0 {
		t.Fatalf("cosmetic edits reported as behavior changes: %+v", got)
	}
}

func TestWorkflowBehaviorUsesStepAndEdgeIdentity(t *testing.T) {
	old, next := architectureFixture(t), architectureFixture(t)
	const workflowID = "workflow:payments/charge"
	workflow := Rows(next, "workflows")[0]
	steps := keyed(Rows(workflow, "steps"), "id")
	steps["step:charge/send"]["timeoutMs"] = float64(2000)
	if got := architectureChanges(old, next); len(got) != 0 {
		t.Fatalf("timeout also reported in architecture/behavior: %+v", got)
	}
	steps["step:charge/save"]["transaction"] = "new-write"
	steps["step:charge/send"]["compensateWith"] = "step:charge/undo"
	Rows(workflow, "edges")[0]["condition"] = "more than one"
	nextSteps := workflow["steps"].([]any)
	workflow["steps"] = append(nextSteps, Record{"id": "step:charge/observe", "kind": "invoke"})
	changes := architectureChanges(old, next)
	requireArchitectureChange(t, changes, "behavior", workflowID, "changed transaction of step:charge/save", false)
	requireArchitectureChange(t, changes, "behavior", workflowID, "changed compensation of step:charge/send", false)
	requireArchitectureChange(t, changes, "behavior", workflowID, "changed workflow edge condition", false)
	requireArchitectureChange(t, changes, "behavior", workflowID, "added workflow step step:charge/observe", false)
}

func TestArchitectureComparesPublicMethodShapesWithoutTypeIDNoise(t *testing.T) {
	old, next := architectureFixture(t), architectureFixture(t)
	const port = "port:payments/inbound/Charger"
	for i, model := range []Record{old, next} {
		typeID := []string{"type:payments/source", "type:payments/generated"}[i]
		model["types"] = append(model["types"].([]any), Record{"id": typeID, "kind": "scalar", "representation": "string"})
		Rows(model, "ports")[0]["methods"] = []any{Record{"name": "Charge", "inputs": []any{typeID}, "outputs": []any{}}}
	}
	if got := architectureChanges(old, next); len(got) != 0 {
		t.Fatalf("equivalent type identities reported as source changes: %+v", got)
	}
	types := Rows(next, "types")
	types[len(types)-1]["representation"] = "integer"
	requireArchitectureChange(t, architectureChanges(old, next), "architecture", port, "changed signature of port method Charge", true)
}
