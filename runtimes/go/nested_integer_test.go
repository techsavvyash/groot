package groot_test

import (
	"context"
	"encoding/json"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/danielgtaylor/huma/v2"
	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/techsavvyash/groot/runtimes/go"
	"github.com/techsavvyash/groot/runtimes/go/fault"
	"github.com/techsavvyash/groot/runtimes/go/httpx"
	"github.com/techsavvyash/groot/runtimes/go/mcpx"
)

type invoiceLine[Quantity int64 | httpx.JSONInt64] struct {
	Quantity Quantity `json:"quantity"`
}

type nestedInvoice[Quantity int64 | httpx.JSONInt64] struct {
	Primary invoiceLine[Quantity]     `json:"primary"`
	Batches [][]invoiceLine[Quantity] `json:"batches"`
	Ratio   float64                   `json:"ratio"`
	Label   string                    `json:"label"`
}

const validNestedInvoice = `{"primary":{"quantity":12.0},"batches":[[{"quantity":1.2e1},{"quantity":0e-500}]],"ratio":1.25,"label":"1.2e1"}`
const normalizedNestedInvoice = `{"primary":{"quantity":12},"batches":[[{"quantity":12},{"quantity":0}]],"ratio":1.25,"label":"1.2e1"}`

func invalidNestedInvoices() []string {
	return []string{
		strings.Replace(validNestedInvoice, "12.0", "12.00000000000000001", 1),
		strings.Replace(validNestedInvoice, ":1.2e1", ":0.999999999999999999", 1),
		strings.Replace(validNestedInvoice, "0e-500", "1e-500", 1),
	}
}

func TestHTTPExactNestedIntegers(t *testing.T) {
	rt := newRuntime(t)
	type input struct {
		Body nestedInvoice[httpx.JSONInt64]
	}
	type output struct {
		Body nestedInvoice[httpx.JSONInt64]
	}
	calls := 0
	huma.Post(rt.HTTP, "/nested-preview", func(_ context.Context, in *input) (*output, error) {
		calls++
		return &output{Body: in.Body}, nil
	})
	invoke := func(body string) *httptest.ResponseRecorder {
		w := httptest.NewRecorder()
		r := localRequest("POST", "/nested-preview", strings.NewReader(body))
		r.Header.Set("Content-Type", "application/json")
		rt.ServeHTTP(w, r)
		return w
	}
	paths := []string{"primary.quantity", "batches[0][0].quantity", "batches[0][1].quantity"}
	for index, body := range invalidNestedInvoices() {
		w := invoke(body)
		var response httpx.PublicError
		err := json.Unmarshal(w.Body.Bytes(), &response)
		if w.Code != 422 || err != nil || response.Code != "groot.invalid_request" ||
			len(response.Fields) != 1 || response.Fields[0] != (fault.FieldIssue{Path: paths[index], Message: "Invalid value"}) {
			t.Errorf("non-integral request returned %d %s", w.Code, w.Body.String())
		}
	}
	w := invoke(validNestedInvoice)
	if w.Code != 200 || strings.TrimSpace(w.Body.String()) != normalizedNestedInvoice || calls != 1 {
		t.Fatalf("expected one successful call with exact field values, got calls=%d, HTTP %d %s", calls, w.Code, w.Body.String())
	}
}

func addNestedInvoiceTool(rt *groot.Runtime, calls *atomic.Int64) {
	mcp.AddTool(rt.MCP, &mcp.Tool{Name: "nested_preview"}, func(_ context.Context, _ *mcp.CallToolRequest, in nestedInvoice[int64]) (*mcp.CallToolResult, nestedInvoice[int64], error) {
		calls.Add(1)
		return nil, in, nil
	})
}

func assertMCPExactNestedIntegers(t *testing.T, session *mcp.ClientSession) {
	t.Helper()
	invoke := func(body string) (*mcp.CallToolResult, error) {
		return session.CallTool(t.Context(), &mcp.CallToolParams{Name: "nested_preview", Arguments: json.RawMessage(body)})
	}
	paths := []string{"primary.quantity", "batches[0][0].quantity", "batches[0][1].quantity"}
	for index, body := range invalidNestedInvoices() {
		result, err := invoke(body)
		if err != nil || result == nil || !result.IsError || result.Meta[mcpx.CodeKey] != "groot.invalid_request" {
			t.Errorf("malformed nested integer: %+v %v", result, err)
			continue
		}
		raw, _ := json.Marshal(result.Meta[mcpx.FieldsKey])
		var fields []fault.FieldIssue
		if err := json.Unmarshal(raw, &fields); err != nil || len(fields) != 1 ||
			fields[0] != (fault.FieldIssue{Path: paths[index], Message: "Invalid value"}) {
			t.Errorf("unexpected invalid integer fields: %s %v", raw, err)
		}
	}
	result, err := invoke(validNestedInvoice)
	if err != nil || result == nil || result.IsError {
		t.Fatalf("valid nested integer: %+v %v", result, err)
	}
	got, err := json.Marshal(result.StructuredContent)
	const sorted = `{"batches":[[{"quantity":12},{"quantity":0}]],"label":"1.2e1","primary":{"quantity":12},"ratio":1.25}`
	if err != nil || string(got) != sorted {
		t.Fatalf("unexpected structured result: %s %v", got, err)
	}
}

func TestMCPHTTPExactNestedIntegers(t *testing.T) {
	rt := newRuntime(t)
	var calls atomic.Int64
	addNestedInvoiceTool(rt, &calls)
	server := httptest.NewServer(rt)
	defer server.Close()
	client := mcp.NewClient(&mcp.Implementation{Name: "test", Version: "1"}, nil)
	session, err := client.Connect(t.Context(), &mcp.StreamableClientTransport{Endpoint: server.URL + "/mcp"}, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer session.Close()
	assertMCPExactNestedIntegers(t, session)
	if got := calls.Load(); got != 1 {
		t.Fatalf("expected one tool handler call, got %d", got)
	}
}
