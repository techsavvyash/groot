package fullmodel

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

const allCoverage = `version: 2
covers: [events, links, storage, telemetry, workflows]
events: []
links: []
storage: []
telemetry: []
workflows: []
`

func TestAuthoredCoverageRequiresAllNativeModules(t *testing.T) {
	first, second := coverageModule("first"), coverageModule("second")
	eventsGap := coverageModel(first)
	eventsGap["incomplete"] = []string{"events"}
	for _, tc := range []struct {
		name                    string
		model                   row
		firstFacts, secondFacts string
		covered                 []string
	}{
		{"older declaration", coverageModel(first), "version: 2\nevents: []\n", "", nil},
		{"partial inventory", coverageModel(first, second), allCoverage, "", nil},
		{"all modules", coverageModel(first, second), allCoverage, allCoverage, coverageSections},
		{"explicit native gap", eventsGap, allCoverage, "", []string{"links", "storage", "telemetry", "workflows"}},
		{"incomplete modules", row{"modules": []row{first}, "operations": []row{}, "incomplete": []string{"modules"}}, allCoverage, "", nil},
		{"empty inventory", coverageModel(), "", "", nil},
		{"inferred peer", coverageModel(first, row{"id": "module:second", "evidence": "inferred", "imports": []string{}, "exports": []string{}}), allCoverage, "", nil},
		{"native graph error", row{"modules": []row{first}, "operations": []row{}, "diagnostics": []row{{"rule": "GRT202", "severity": "error", "message": "A provider is unresolved"}}}, allCoverage, "", nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			writeCoverage(t, dir, "first", tc.firstFacts)
			writeCoverage(t, dir, "second", tc.secondFacts)
			result, err := Build(dir, "books", "go", tc.model, nil)
			if err != nil {
				t.Fatal(err)
			}
			if _, exists := result["covers"]; exists {
				t.Fatal("source-only coverage escaped into IR")
			}
			for _, section := range coverageSections {
				if incomplete := slices.Contains(stringsField(result, "incomplete"), section); incomplete == slices.Contains(tc.covered, section) {
					t.Fatalf("incorrect %s coverage: %v", section, result["incomplete"])
				}
			}
		})
	}
}

func TestInvalidCoverageClaims(t *testing.T) {
	for _, tc := range []struct{ yaml, want string }{
		{"covers: []", "nonempty list"},
		{"covers: [events, events]\nevents: []", "duplicate"},
		{"covers: [routes]\nroutes: []", "accepts only"},
		{"covers: [42]", "accepts only"},
		{"covers: [storage]\nstorage: null", "explicit storage list"},
		{"covers: [links]", "explicit links list"},
		{"covers: [links]\nlinks: []", "native declaration"},
	} {
		t.Run(tc.want, func(t *testing.T) {
			dir := t.TempDir()
			module := "first"
			if tc.want == "native declaration" {
				module = "unknown"
			}
			writeCoverage(t, dir, module, "version: 2\n"+tc.yaml+"\n")
			_, err := Build(dir, "books", "go", coverageModel(coverageModule("first")), nil)
			if err == nil || !strings.Contains(err.Error(), tc.want) || !strings.Contains(err.Error(), "groot.model.yaml") {
				t.Fatalf("wanted %q with provenance, got %v", tc.want, err)
			}
		})
	}
}

func TestWorkflowCoverageTracksNewOperations(t *testing.T) {
	const operation = `  - id: workflow:first/preview
    moduleId: module:first
    operationId: operation:first/preview
    complete: true
    steps: [{id: "step:finish", kind: end}]
    edges: []
`
	for _, tc := range []struct {
		name, workflow string
		operationNames []string
		incomplete     string
		wantIncomplete bool
	}{
		{"exact", operation, []string{"preview"}, "", false},
		{"new operation", operation, []string{"preview", "estimate"}, "", true},
		{"false completeness", strings.Replace(operation, "complete: true", "complete: false", 1), []string{"preview"}, "", true},
		{"unreliable operations", operation, []string{"preview"}, "operations", true},
		{"unknown routes", operation, []string{"preview"}, "routes", true},
		{"unknown tools", operation, []string{"preview"}, "tools", true},
		{"unknown hosts", operation, []string{"preview"}, "hosts", true},
		{"ambiguous coverage", operation + strings.Replace(operation, "workflow:first/preview", "workflow:first/second", 1), []string{"preview"}, "", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			writeCoverage(t, dir, "first", "version: 2\ncovers: [workflows]\nworkflows:\n"+tc.workflow)
			model := coverageModel(coverageModule("first"))
			var operations []row
			for _, name := range tc.operationNames {
				operations = append(operations, row{"id": "operation:first/" + name, "moduleId": "module:first", "kind": "operation", "portIds": []string{}})
			}
			model["operations"] = operations
			if tc.incomplete != "" {
				model["incomplete"] = []string{tc.incomplete}
			}
			result, err := Build(dir, "books", "go", model, nil)
			if err != nil {
				t.Fatal(err)
			}
			if incomplete := slices.Contains(stringsField(result, "incomplete"), "workflows"); incomplete != tc.wantIncomplete {
				t.Fatalf("incorrect workflow completeness: %v", result["incomplete"])
			}
		})
	}
}

func TestStorageCoverageRequiresExactProviderEvidence(t *testing.T) {
	const port = "port:first/outbound/Store"
	const memory = "provider:first/store/memory"
	const postgres = "provider:first/store/postgres"
	const family = "family:first/store"
	const requirement = "requirement:first/store"
	const owner = "module:first"
	for _, tc := range []struct {
		name, binding   string
		implementations []string
		want            bool
	}{
		{"both", family, []string{memory, postgres}, true},
		{"missing", family, []string{memory}, false},
		{"duplicate", family, []string{memory, postgres, postgres}, false},
		{"unresolved", "", []string{memory, postgres}, false},
		{"wrong binding", memory, []string{memory, postgres}, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			items := make([]any, 0, len(tc.implementations))
			for _, id := range tc.implementations {
				items = append(items, row{"providerId": id})
			}
			model := row{
				"storage": []any{row{"moduleId": owner, "portId": port, "implementations": items, "evidence": "declared"}},
				"ports":   []any{row{"id": port, "moduleId": owner, "direction": "outbound", "evidence": "native"}},
				"providers": []any{
					row{"id": memory, "moduleId": owner, "kind": "candidate", "portIds": []any{port}, "evidence": "native"},
					row{"id": postgres, "moduleId": owner, "kind": "candidate", "portIds": []any{port}, "evidence": "native"},
				},
				"families":     []any{row{"id": family, "moduleId": owner, "portIds": []any{port}, "evidence": "declared", "candidates": []any{row{"providerId": memory}, row{"providerId": postgres}}}},
				"requirements": []any{row{"id": requirement, "portId": port}},
				"bindings":     []any{row{"requirementId": requirement, "targetId": tc.binding}},
			}
			if got := storageCoverage(model); got != tc.want {
				t.Fatalf("storage coverage = %v, want %v", got, tc.want)
			}
		})
	}
}

func coverageModule(name string) row {
	return row{"id": "module:" + name, "evidence": "native", "imports": []string{}, "exports": []string{}}
}

func coverageModel(modules ...row) row {
	if modules == nil {
		modules = []row{}
	}
	return row{"modules": modules, "operations": []row{}, "hosts": []row{}, "routes": []row{}, "tools": []row{}}
}

func writeCoverage(t *testing.T, root, module, source string) {
	t.Helper()
	if source == "" {
		return
	}
	dir := filepath.Join(root, "internal", module)
	if err := os.MkdirAll(dir, 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "groot.model.yaml"), []byte(source), 0600); err != nil {
		t.Fatal(err)
	}
}
