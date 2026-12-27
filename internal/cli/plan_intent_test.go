package cli

import (
	"testing"

	"github.com/techsavvyash/groot/internal/modelquery"
	"github.com/techsavvyash/groot/internal/planning"
)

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
