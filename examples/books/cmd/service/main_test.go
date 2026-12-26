package main

import (
	"context"
	"encoding/json"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/techsavvyash/groot/runtimes/go"
	"github.com/techsavvyash/groot/runtimes/go/mcpx"
)

func TestBooks(t *testing.T) {
	rt, cleanup, err := buildApp(groot.Config{Addr: "127.0.0.1:0"})
	if err != nil {
		t.Fatal(err)
	}
	defer cleanup()

	request := func(method, path, body string, want int, out any) {
		t.Helper()
		r := httptest.NewRequest(method, path, strings.NewReader(body))
		// Match the local listener. httptest's default peer is off-loopback.
		r.RemoteAddr = "127.0.0.1:4321"
		r.Host = "127.0.0.1"
		if body != "" {
			r.Header.Set("Content-Type", "application/json")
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
	request("POST", previewPath, `{"quantity":0,"unit_price_paise":10000}`, 422, nil)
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
	if len(list.Tools) != 1 || list.Tools[0].Name != name || list.Tools[0].OutputSchema == nil {
		t.Fatalf("unexpected tools %+v", list)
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
}
