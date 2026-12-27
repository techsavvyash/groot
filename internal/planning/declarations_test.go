package planning

import (
	"reflect"
	"strings"
	"testing"
)

const exampleIntent = `
version: 1
application: {name: payments, language: go, module: example.org/payments}
modules:
  - name: payments
    layout: split
    ports:
      outbound: [{name: payment-store}, {name: audit-log}]
      inbound: [{name: preview, implementation: create}]
    adapters:
      - name: memory
        implements: [payment-store, audit-log]
        family: persistence
        default: true
      - name: sql
        implements: [payment-store, audit-log]
        family: persistence
        driver: postgres
    services:
      - name: create
        requires: [payment-store, audit-log]
    transports:
      http:
        - {operation: create, method: POST, path: /v1/payments}
      mcp:
        - {operation: simulate, uses: [preview], controller: checks, name: preview_payment}
`

func TestApplicationLowersNativePlan(t *testing.T) {
	got, err := ParseApplication([]byte(exampleIntent))
	if err != nil {
		t.Fatal(err)
	}
	want := Spec{
		Application: &Application{Name: "payments", Language: "go", Module: "example.org/payments"},
		Steps: []Step{
			{"module", "payments", []string{"--layout", "split"}},
			{"port", "payments/payment-store", []string{"outbound"}},
			{"port", "payments/audit-log", []string{"outbound"}},
			{"adapter", "payments/memory", []string{"outbound", "--implements", "PaymentStore,AuditLog", "--family", "persistence", "--default"}},
			{"adapter", "payments/sql", []string{"outbound", "--implements", "PaymentStore,AuditLog", "--family", "persistence", "--driver", "postgres"}},
			{"service", "payments/create", []string{"--requires", "PaymentStore,AuditLog"}},
			{"port", "payments/preview", []string{"inbound", "--implementation", "Create"}},
			{"http", "payments/create", []string{"--method", "POST", "--path", "/v1/payments"}},
			{"mcp", "payments/simulate", []string{"--uses", "Preview", "--controller", "Checks", "--name", "preview_payment"}},
		},
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("got %#v, want %#v", got, want)
	}
}

func TestApplicationRejectsAmbiguousOrUnsupportedIntent(t *testing.T) {
	for _, edit := range [][2]string{
		{"version: 1", "version: \"1\""},
		{"name: payments, language", "name: 2026, language"},
		{"language: go", "language: typescript"},
		{"example.org/payments", "../elsewhere"},
		{"name: payments, language", "name: " + strings.Repeat("a", 65) + ", language"},
		{"layout: split", "layout: &name split"},
		{"layout: split", "layout: !custom split"},
		{"layout: split", "layout: split\n    layout: compact"},
		{"layout: split", "null: split"},
		{"layout: split", "layout: split\n    password: do-not-print"},
		{"default: true", "bind: false"},
		{"default: true", "default: \"true\""},
		{"implements: [payment-store, audit-log]", "implements: []"},
		{"requires: [payment-store, audit-log]", "requires: [payment-store, payment-store]"},
		{"method: POST", "method: TRACE"},
		{"/v1/payments", "/v1/../payments"},
		{"/v1/payments", "/v1//payments"},
		{"/v1/payments", "/healthz"},
		{"/v1/payments", "/readyz/status"},
		{"/v1/payments", "/openapi.json"},
		{"/v1/payments", "/docs/search"},
		{"/v1/payments", "/mcp"},
		{"/v1/payments", "/v1/payments?admin=true"},
		{"/v1/payments", "/" + strings.Repeat("x", 512)},
		{"name: preview_payment", "path: /tool"},
		{"name: preview_payment", "name: 'unexpected tool'"},
		{"name: create\n", "name: create\n        transports: [http]\n"},
	} {
		candidate := strings.Replace(exampleIntent, edit[0], edit[1], 1)
		_, err := ParseApplication([]byte(candidate))
		if err == nil || strings.Contains(err.Error(), "do-not-print") {
			t.Errorf("accepted or leaked invalid %q", edit[1])
		}
	}
	if _, err := ParseApplication([]byte(exampleIntent + "\n---\nversion: 1\n")); err == nil {
		t.Fatal("accepted a second YAML document")
	}
}

func TestPlanRejectsTransportOptionConfusion(t *testing.T) {
	for _, step := range []Step{
		{"mcp", "quotes/create", []string{"--path", "/v1/quotes"}},
		{"http", "quotes/create", []string{"--name", "create_quote"}},
		{"http", "quotes/create", []string{"--path", "/mcp/sub"}},
		{"service", "quotes/" + strings.Repeat("x", 65), nil},
		{"adapter", "quotes/pg", []string{"outbound", "--family", "storage", "--bind"}},
		{"http", "quotes/create", []string{"--method", "PATCH", "--method", "GET"}},
		{"http", "quotes/create", []string{"--path", "/v1/quotes", "--path", "/v1/other"}},
		{"service", "quotes/create", []string{"--requires", "Store,Store"}},
		{"service", "quotes/create", []string{"--requires", "Store,../Other"}},
	} {
		if err := ValidateStep(step); err == nil {
			t.Errorf("accepted %#v", step)
		}
	}
}
