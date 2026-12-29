package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"example.com/books-go/internal/bootstrap"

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
	policy := bootstrap.Application.Access
	var httpSession, mcpSession string
	if policy != nil {
		httpSession = os.Getenv("BOOKS_TEST_HTTP_SESSION")
		mcpSession = os.Getenv("BOOKS_TEST_MCP_SESSION")
		if httpSession == "" || mcpSession == "" {
			t.Fatal("protected Books tests require BOOKS_TEST_HTTP_SESSION and BOOKS_TEST_MCP_SESSION")
		}
		t.Setenv("BOOKS_TEST_HTTP_SESSION", "")
		t.Setenv("BOOKS_TEST_MCP_SESSION", "")
	}
	sessions := []string{httpSession, mcpSession}
	if len(httpSession) < len(mcpSession) {
		sessions[0], sessions[1] = sessions[1], sessions[0]
	}
	redact := func(message string) string {
		for _, session := range sessions {
			if session != "" {
				message = strings.ReplaceAll(message, session, "[redacted]")
			}
		}
		return message
	}
	failf := func(format string, args ...any) {
		t.Helper()
		t.Fatal(redact(fmt.Sprintf(format, args...)))
	}
	rt, cleanup, err := buildApp(groot.Config{Addr: "127.0.0.1:0", Access: policy})
	if err != nil {
		failf("build Books test host: %v", err)
	}
	defer cleanup()

	requestWithContentType := func(method, path, body, contentType string, want int, out any) {
		t.Helper()
		r := httptest.NewRequest(method, path, strings.NewReader(body))
		// Match the local listener. httptest's default peer is off-loopback.
		r.RemoteAddr = "127.0.0.1:4321"
		r.Host = "127.0.0.1"
		if httpSession != "" {
			r.Header.Set("Authorization", "Bearer "+httpSession)
		}
		if contentType != "" {
			r.Header.Set("Content-Type", contentType)
		}
		w := httptest.NewRecorder()
		rt.ServeHTTP(w, r)
		if w.Code != want {
			failf("%s %s returned %d, want %d, body %s", method, path, w.Code, want, w.Body)
		}
		if out != nil {
			if err := json.Unmarshal(w.Body.Bytes(), out); err != nil {
				failf("%v", err)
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
	if policy != nil {
		anonymous := httptest.NewRequest(http.MethodGet, plansPath, nil)
		anonymous.RemoteAddr = "127.0.0.1:4321"
		anonymous.Host = "127.0.0.1"
		response := httptest.NewRecorder()
		rt.ServeHTTP(response, anonymous)
		if response.Code != http.StatusUnauthorized {
			failf("anonymous Books HTTP request returned %d, want 401", response.Code)
		}
	}
	request("POST", previewPath, `{"quantity":12,"unit_price_paise":10000}`, 200, &preview)
	if preview.Subtotal != 120000 || preview.Discount != 6000 || preview.Total != 114000 {
		failf("unexpected total %+v", preview)
	}
	for _, contentType := range []string{"application/json", "APPLICATION/JSON", "application/vnd.books+json", "application/json; charset=utf-8", ""} {
		original := preview
		requestWithContentType("POST", previewPath, `{"quantity":1.2e1,"unit_price_paise":10000.0}`, contentType, 200, &preview)
		if preview != original {
			failf("unexpected total for %q: %+v", contentType, preview)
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
			failf("unexpected validation error %+v", failure)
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
			failf("unexpected error response %+v", failure)
		}
	}
	var plans struct {
		Counts []int64 `json:"counts"`
	}
	request("GET", plansPath, "", 200, &plans)
	if !slices.Equal(plans.Counts, []int64{1, 3}) {
		failf("unexpected counts %v", plans.Counts)
	}
	var schema struct {
		Security []map[string][]string `json:"security"`
		Paths    map[string]map[string]struct {
			OperationID string `json:"operationId"`
		}
	}
	if policy == nil {
		request("GET", "/openapi.json", "", http.StatusOK, &schema)
	} else {
		// Protected Go hosts disable live documentation. The exported
		// contract keeps the same operation identities.
		request("GET", "/openapi.json", "", http.StatusNotFound, nil)
		exported, err := os.ReadFile("api/openapi.json")
		if err != nil {
			failf("%v", err)
		}
		if err := json.Unmarshal(exported, &schema); err != nil {
			failf("%v", err)
		}
		if !reflect.DeepEqual(schema.Security, []map[string][]string{{"GrootBearer": {}}}) {
			t.Fatal("exported Books contract must require GrootBearer")
		}
	}
	if schema.Paths[previewPath]["post"].OperationID != "previewInvoice" || schema.Paths[plansPath]["get"].OperationID != "listPaymentPlans" {
		failf("missing operations in %v", schema.Paths)
	}

	srv := httptest.NewServer(rt)
	defer srv.Close()
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	transport := &mcp.StreamableClientTransport{Endpoint: srv.URL + "/mcp"}
	if policy != nil {
		anonymous, err := http.NewRequestWithContext(ctx, http.MethodGet, transport.Endpoint, nil)
		if err != nil {
			failf("create anonymous MCP request: %v", err)
		}
		response, err := srv.Client().Do(anonymous)
		if err != nil {
			failf("send anonymous MCP request: %v", err)
		}
		response.Body.Close()
		if response.StatusCode != http.StatusUnauthorized {
			failf("anonymous Books MCP request returned %d, want 401", response.StatusCode)
		}
		transport.HTTPClient = &http.Client{
			Transport: booksTestBearer{
				localHost: strings.TrimPrefix(srv.URL, "http://"),
				session:   mcpSession,
				base:      srv.Client().Transport,
			},
			CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
		}
	}
	client := mcp.NewClient(&mcp.Implementation{Name: "books-test", Version: "1.0.0"}, nil)
	session, err := client.Connect(ctx, transport, nil)
	if err != nil {
		failf("%v", err)
	}
	defer session.Close()
	list, err := session.ListTools(ctx, nil)
	if err != nil {
		failf("%v", err)
	}
	const name = "preview_payment_plan"
	byName := func(tool *mcp.Tool) bool { return tool.Name == name }
	live := slices.IndexFunc(list.Tools, byName)
	if live < 0 || list.Tools[live].OutputSchema == nil || list.Tools[live].Annotations == nil || !list.Tools[live].Annotations.ReadOnlyHint {
		failf("unexpected tools %+v", list)
	}
	var offline mcp.ListToolsResult
	exported, err := os.ReadFile("api/mcp.json")
	if err != nil {
		failf("%v", err)
	}
	if err := json.Unmarshal(exported, &offline); err != nil {
		failf("%v", err)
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
			failf("%v", err)
		}
		return result
	}
	got := call(12, 3)
	if got.IsError {
		failf("unexpected error %v", got.Content)
	}
	raw, err := json.Marshal(got.StructuredContent)
	if err != nil {
		failf("%v", err)
	}
	var split struct {
		Total       int64   `json:"total_paise"`
		Instalments []int64 `json:"instalments_paise"`
	}
	if err := json.Unmarshal(raw, &split); err != nil {
		failf("%v", err)
	}
	if split.Total != preview.Total || !slices.Equal(split.Instalments, []int64{38000, 38000, 38000}) {
		failf("unexpected split %+v", split)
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
			t.Error(redact(fmt.Sprintf("wanted %s, received %+v", tc.code, result)))
		}
	}
	badArguments, err := session.CallTool(ctx, &mcp.CallToolParams{Name: name, Arguments: map[string]any{
		"units": "private-request-value", "price_paise": 10000, "payments": 3,
	}})
	if err != nil {
		failf("%v", err)
	}
	data, err := json.Marshal(badArguments)
	if err != nil || !badArguments.IsError || badArguments.Meta[mcpx.CodeKey] != "groot.invalid_request" || strings.Contains(string(data), "private-request-value") {
		failf("unexpected validation error: %s (%v)", data, err)
	}
}

// booksTestBearer supplies credentials only to the test server that owns the
// MCP session, even if the SDK encounters a different origin.
type booksTestBearer struct {
	localHost string
	session   string
	base      http.RoundTripper
}

func (b booksTestBearer) RoundTrip(request *http.Request) (*http.Response, error) {
	if request.URL.Scheme != "http" || request.URL.Host != b.localHost {
		return nil, errors.New("MCP test credentials require the local Books test host")
	}
	scoped := request.Clone(request.Context())
	scoped.Header.Set("Authorization", "Bearer "+b.session)
	return b.base.RoundTrip(scoped)
}
