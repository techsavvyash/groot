package main

import (
	"context"
	"encoding/json"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/techsavvyash/groot/runtimes/go"
	"github.com/techsavvyash/groot/runtimes/go/mcpx"
)

func TestBooks(t *testing.T) {
	const selector = "GROOT_INVOICES__CATALOG__PROVIDER"
	dsn := os.Getenv("GROOT_TEST_POSTGRES")
	var providers []string
	switch selected := os.Getenv(selector); selected {
	case "":
		providers = []string{"memory"}
		if dsn != "" {
			providers = append(providers, "postgres")
		}
	case "memory", "postgres":
		providers = []string{selected}
	default:
		t.Fatalf("%s must select memory or postgres", selector)
	}
	for _, provider := range providers {
		t.Run(provider, func(t *testing.T) {
			testDSN := ""
			if provider == "postgres" {
				if dsn == "" {
					t.Fatal("set GROOT_TEST_POSTGRES to a migrated disposable Books test database to test the postgres provider")
				}
				testDSN = dsn
				for _, entry := range os.Environ() {
					key, _, _ := strings.Cut(entry, "=")
					if strings.HasPrefix(key, "PG") {
						t.Setenv(key, "")
					}
				}
				t.Setenv("PGPASSFILE", filepath.Join(t.TempDir(), "pgpass"))
			}
			t.Setenv(selector, provider)
			t.Setenv("GROOT_INVOICES__POSTGRES__DSN", testDSN)
			exerciseBooks(t)
		})
	}
}

func exerciseBooks(t *testing.T) {
	t.Helper()
	t.Setenv("GROOT_ENV", "test")
	t.Chdir("../..")
	rt, cleanup, err := buildApp(groot.Config{Addr: "127.0.0.1:0"})
	if err != nil {
		t.Fatal(err)
	}
	defer cleanup()

	requestWithContentType := func(method, path, body, contentType string, want int, out any) {
		t.Helper()
		r := httptest.NewRequest(method, path, strings.NewReader(body))
		// Match the local listener. httptest's default peer is off-loopback.
		r.RemoteAddr = "127.0.0.1:4321"
		r.Host = "127.0.0.1"
		if contentType != "" {
			r.Header.Set("Content-Type", contentType)
		}
		w := httptest.NewRecorder()
		rt.ServeHTTP(w, r)
		if w.Code != want {
			t.Fatalf("%s %s returned %d, want %d, body %s", method, path, w.Code, want, w.Body)
		}
		if out != nil {
			if err := json.Unmarshal(w.Body.Bytes(), out); err != nil {
				t.Fatal(err)
			}
		}
	}
	request := func(method, path, body string, want int, out any) {
		t.Helper()
		contentType := ""
		if body != "" {
			contentType = "application/json"
		}
		requestWithContentType(method, path, body, contentType, want, out)
	}
	var preview struct {
		Subtotal int64 `json:"subtotal_paise"`
		Discount int64 `json:"discount_paise"`
		Total    int64 `json:"total_paise"`
	}
	const previewPath = "/v1/invoices/preview"
	const plansPath = "/v1/payment-plans"
	request("POST", previewPath, `{"quantity":12,"unit_price_paise":10000}`, 200, &preview)
	if preview.Subtotal != 120000 || preview.Discount != 6000 || preview.Total != 114000 {
		t.Fatalf("unexpected total %+v", preview)
	}
	for _, contentType := range []string{"application/json", "APPLICATION/JSON", "application/vnd.books+json", "application/json; charset=utf-8", ""} {
		original := preview
		requestWithContentType("POST", previewPath, `{"quantity":1.2e1,"unit_price_paise":10000.0}`, contentType, 200, &preview)
		if preview != original {
			t.Fatalf("unexpected total for %q: %+v", contentType, preview)
		}
	}
	for _, invalid := range []string{
		`{"quantity":0,"unit_price_paise":10000}`,
		`{"quantity":100001,"unit_price_paise":10000}`,
		`{"quantity":12,"unit_price_paise":1000000001}`,
		`{"quantity":"12","unit_price_paise":10000}`,
		`{"quantity":1.5,"unit_price_paise":10000}`,
		`{"quantity":12.00000000000000001,"unit_price_paise":10000}`,
		`{"QUANTITY":12,"unit_price_paise":10000}`,
		`{"quantity":12,"UNIT_PRICE_PAISE":10000}`,
		`{"quantity":12,"QUANTITY":12,"unit_price_paise":10000}`,
		`{"quantity":12,"unit_price_paise":10000,"UNIT_PRICE_PAISE":10000}`,
		`{"quantity":12}`,
		`{"quantity":12,"unit_price_paise":10000,"extra":"private"}`,
	} {
		var failure struct {
			Code    string `json:"code"`
			Message string `json:"message"`
		}
		request("POST", previewPath, invalid, 422, &failure)
		if failure.Code != "groot.invalid_request" || failure.Message != "Invalid request" {
			t.Fatalf("unexpected validation error %+v", failure)
		}
	}
	for _, tc := range []struct {
		body, contentType string
		status            int
	}{
		{"", "application/json", 400},
		{`{"quantity":`, "application/json", 400},
		{`{"quantity":12,"unit_price_paise":10000}`, "text/plain", 415},
	} {
		var failure struct {
			Code    string `json:"code"`
			Message string `json:"message"`
		}
		requestWithContentType("POST", previewPath, tc.body, tc.contentType, tc.status, &failure)
		if failure.Code != "groot.invalid_request" || failure.Message != "Invalid request" {
			t.Fatalf("unexpected error response %+v", failure)
		}
	}
	var plans struct {
		Counts []int64 `json:"counts"`
	}
	request("GET", plansPath, "", 200, &plans)
	if !slices.Equal(plans.Counts, []int64{1, 3}) {
		t.Fatalf("unexpected counts %v", plans.Counts)
	}
	var schema struct {
		Paths map[string]map[string]struct {
			OperationID string `json:"operationId"`
		}
	}
	request("GET", "/openapi.json", "", 200, &schema)
	if schema.Paths[previewPath]["post"].OperationID != "previewInvoice" || schema.Paths[plansPath]["get"].OperationID != "listPaymentPlans" {
		t.Fatalf("missing operations in %v", schema.Paths)
	}

	srv := httptest.NewServer(rt)
	defer srv.Close()
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	client := mcp.NewClient(&mcp.Implementation{Name: "books-test", Version: "1.0.0"}, nil)
	session, err := client.Connect(ctx, &mcp.StreamableClientTransport{Endpoint: srv.URL + "/mcp"}, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer session.Close()
	list, err := session.ListTools(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	const name = "preview_payment_plan"
	byName := func(tool *mcp.Tool) bool { return tool.Name == name }
	live := slices.IndexFunc(list.Tools, byName)
	if live < 0 || list.Tools[live].OutputSchema == nil || list.Tools[live].Annotations == nil || !list.Tools[live].Annotations.ReadOnlyHint {
		t.Fatalf("unexpected tools %+v", list)
	}
	var offline mcp.ListToolsResult
	exported, err := os.ReadFile("api/mcp.json")
	if err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(exported, &offline); err != nil {
		t.Fatal(err)
	}
	export := slices.IndexFunc(offline.Tools, byName)
	if export < 0 || !reflect.DeepEqual(list.Tools[live].OutputSchema, offline.Tools[export].OutputSchema) {
		t.Fatal("the live tool output schema differs from api/mcp.json")
	}
	call := func(units, payments int) *mcp.CallToolResult {
		t.Helper()
		result, err := session.CallTool(ctx, &mcp.CallToolParams{Name: name, Arguments: map[string]int{
			"units": units, "price_paise": 10000, "payments": payments,
		}})
		if err != nil {
			t.Fatal(err)
		}
		return result
	}
	got := call(12, 3)
	if got.IsError {
		t.Fatalf("unexpected error %v", got.Content)
	}
	raw, err := json.Marshal(got.StructuredContent)
	if err != nil {
		t.Fatal(err)
	}
	var split struct {
		Total       int64   `json:"total_paise"`
		Instalments []int64 `json:"instalments_paise"`
	}
	if err := json.Unmarshal(raw, &split); err != nil {
		t.Fatal(err)
	}
	if split.Total != preview.Total || !slices.Equal(split.Instalments, []int64{38000, 38000, 38000}) {
		t.Fatalf("unexpected split %+v", split)
	}
	for _, tc := range []struct {
		units, payments int
		code            string
	}{
		{0, 3, "invoices.invalid_line"},
		{12, 2, "invoices.plan_unavailable"},
	} {
		result := call(tc.units, tc.payments)
		if !result.IsError || result.Meta[mcpx.CodeKey] != tc.code {
			t.Errorf("wanted %s, received %+v", tc.code, result)
		}
	}
	badArguments, err := session.CallTool(ctx, &mcp.CallToolParams{Name: name, Arguments: map[string]any{
		"units": "private-request-value", "price_paise": 10000, "payments": 3,
	}})
	if err != nil {
		t.Fatal(err)
	}
	data, err := json.Marshal(badArguments)
	if err != nil || !badArguments.IsError || badArguments.Meta[mcpx.CodeKey] != "groot.invalid_request" || strings.Contains(string(data), "private-request-value") {
		t.Fatalf("unexpected validation error: %s (%v)", data, err)
	}
}
