package cli

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/techsavvyash/groot/internal/modelquery"
	"github.com/techsavvyash/groot/internal/planning"
)

func TestPlanRejectsInvalidChildIR(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("requires shell fixtures")
	}
	dir := t.TempDir()
	runner := planRunner{executable: filepath.Join(dir, "inspect"), name: "checkout", language: "go"}
	if err := os.WriteFile(runner.executable, []byte("#!/bin/sh\ncat response.json\n"), 0755); err != nil {
		t.Fatal(err)
	}
	write := func(raw string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(dir, "response.json"), []byte(raw), 0644); err != nil {
			t.Fatal(err)
		}
	}
	for _, raw := range []string{
		`{"irVersion":"1.0","language":"typescript","modules":[]}`,
		`{"irVersion":"2.0","irVersion":"1.0","language":"go","modules":[]}`,
		`{"irVersion":"1.0","language":"go","Modules":[]}`,
	} {
		write(raw)
		if _, err := runner.Inspect(dir); err == nil {
			t.Errorf("accepted ambiguous or foreign provider export: %s", raw)
		}
	}
	write(`{"irVersion":"1.0","language":"go","modules":[]}`)
	if _, err := runner.Inspect(dir); err != nil {
		t.Fatal(err)
	}
	seeds := snapshotSeeds(t)
	renamed := strings.Replace(string(seeds[0]), `"name": "checkout"`, `"name": "wrong-app"`, 1)
	for _, raw := range []string{`null`, `{}`, `{"irVersion":"1.0","language":"go","modules":[]}`, string(seeds[1]), renamed} {
		write(raw)
		if _, err := runner.ValidateIntent(dir, nil); err == nil {
			t.Errorf("accepted invalid full snapshot of length %d", len(raw))
		}
		if runner.pristineIR != nil {
			t.Error("cached invalid inspection evidence")
		}
	}
	write(string(seeds[0]))
	if _, err := runner.ValidateIntent(dir, nil); err != nil {
		t.Fatal(err)
	}
}

func TestPlanChecksAllExplicitServicePortsOnOneProvider(t *testing.T) {
	const a = "port:invoices/inbound/PlanLister"
	const b = "port:invoices/inbound/PlanSplitter"
	steps := []planning.Step{
		{Kind: "service", Target: "invoices/plans"},
		{Kind: "port", Target: "invoices/plan-lister", Args: []string{"inbound", "--implementation", "Plans"}},
		{Kind: "port", Target: "invoices/plan-splitter", Args: []string{"inbound", "--implementation", "Plans"}},
	}
	p := modelquery.Record{"id": "provider:invoices/Plans", "moduleId": "module:invoices", "kind": "service", "portIds": []any{a, b}}
	other := modelquery.Record{"id": "provider:invoices/Other", "moduleId": "module:invoices", "kind": "service", "portIds": []any{}}
	m := modelquery.Record{
		"providers": []any{p, other},
		"ports":     []any{modelquery.Record{"id": a}, modelquery.Record{"id": b}},
	}
	check := func(steps []planning.Step) error {
		return (planRunner{}).validateStep("", m, modelquery.Build(m), steps[0], steps)
	}
	if err := check(steps); err != nil {
		t.Fatal(err)
	}
	if err := check(steps[:1]); err == nil {
		t.Fatal("missing implicit port accepted when no replacement was declared")
	}
	p["portIds"] = []any{a}
	other["portIds"] = []any{b}
	if err := check(steps); err == nil {
		t.Fatal("split implementations were accepted for a shared provider")
	}
}

func TestPlanRecognizesMovedFaultButChecksItsPublicContract(t *testing.T) {
	item := modelquery.Record{"code": "invoices.invalid_line", "category": "invalid", "id": "error:invoices/invalid_line"}
	m := modelquery.Record{"errors": []any{item}}
	step := planning.Step{Kind: "error", Target: "invoices/invalid-line", Args: []string{"--kind", "invalid"}}
	check := func() error { return (planRunner{}).validateStep("", m, modelquery.Build(m), step, nil) }
	if err := check(); err != nil {
		t.Fatal(err)
	}
	item["category"] = "unavailable"
	if err := check(); err == nil {
		t.Fatal("accepted changed category")
	}
	item["category"] = "invalid"
	item["code"] = "invoices.invalidline"
	if err := check(); err == nil {
		t.Fatal("accepted changed public error code")
	}
}
