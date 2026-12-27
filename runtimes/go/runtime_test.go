package groot_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/danielgtaylor/huma/v2"
	"github.com/modelcontextprotocol/go-sdk/jsonrpc"
	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/techsavvyash/groot/runtimes/go"
	"github.com/techsavvyash/groot/runtimes/go/fault"
	"github.com/techsavvyash/groot/runtimes/go/httpx"
	"github.com/techsavvyash/groot/runtimes/go/mcpx"
)

var errStore = errors.New("private store cause")
var store = fault.Define(errStore, "orders.store", fault.Unavailable, "Please retry")

func TestMCPArgumentEnvelope(t *testing.T) {
	rt := newRuntime(t)
	mcp.AddTool(rt.MCP, &mcp.Tool{Name: "list"}, func(context.Context, *mcp.CallToolRequest, struct{}) (*mcp.CallToolResult, struct{}, error) {
		return nil, struct{}{}, nil
	})
	server := httptest.NewServer(rt)
	defer server.Close()
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	client := mcp.NewClient(&mcp.Implementation{Name: "test", Version: "1"}, nil)
	session, err := client.Connect(ctx, &mcp.StreamableClientTransport{Endpoint: server.URL + "/mcp"}, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer session.Close()

	for _, input := range []any{nil, json.RawMessage(`{}`)} {
		result, err := session.CallTool(ctx, &mcp.CallToolParams{Name: "list", Arguments: input})
		if err != nil || result == nil || result.IsError {
			t.Fatalf("expected successful no-arg call, got %+v %v", result, err)
		}
	}
	for _, raw := range []string{`[]`, `null`, `true`, `12`, `"private-argument"`} {
		_, err := session.CallTool(ctx, &mcp.CallToolParams{Name: "list", Arguments: json.RawMessage(raw)})
		var protocol *jsonrpc.Error
		if !errors.As(err, &protocol) || protocol.Code != jsonrpc.CodeInvalidParams || protocol.Message != "Tool call failed" {
			t.Errorf("invalid argument envelope %.30s: %v", raw, err)
		}
	}
	result, err := session.CallTool(ctx, &mcp.CallToolParams{Name: "list", Arguments: map[string]string{"unknown": "private-argument"}})
	if err != nil || result == nil || !result.IsError || result.Meta[mcpx.CodeKey] != "groot.invalid_request" || strings.Contains(fmt.Sprintf("%+v", result), "private-argument") {
		t.Fatalf("JSON object schema failure: %+v %v", result, err)
	}
}

func TestMCPExactIntegerArguments(t *testing.T) {
	rt := newRuntime(t)
	type input struct {
		Quantity int64 `json:"quantity"`
	}
	var calls atomic.Int64
	mcp.AddTool(rt.MCP, &mcp.Tool{Name: "preview"}, func(_ context.Context, _ *mcp.CallToolRequest, args input) (*mcp.CallToolResult, input, error) {
		calls.Add(1)
		return nil, args, nil
	})
	server := httptest.NewServer(rt)
	defer server.Close()
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	client := mcp.NewClient(&mcp.Implementation{Name: "test", Version: "1"}, nil)
	session, err := client.Connect(ctx, &mcp.StreamableClientTransport{Endpoint: server.URL + "/mcp"}, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer session.Close()
	for _, literal := range []string{"12.00000000000000001", "1e-500", "0.999999999999999999", "1.5"} {
		result, err := session.CallTool(ctx, &mcp.CallToolParams{Name: "preview", Arguments: json.RawMessage(`{"quantity":` + literal + `}`)})
		if err != nil || result == nil || !result.IsError || result.Meta[mcpx.CodeKey] != "groot.invalid_request" {
			t.Errorf("invalid integer %s: %+v %v", literal, result, err)
		} else if fields, _ := json.Marshal(result.Meta[mcpx.FieldsKey]); !strings.Contains(string(fields), `"path":"quantity"`) {
			t.Errorf("missing path for invalid integer %s: %s", literal, fields)
		}
	}
	if calls.Load() != 0 {
		t.Fatal("tool handler accepted an invalid integer")
	}
	for _, literal := range []string{"12", "12.0", "1.2e1"} {
		result, err := session.CallTool(ctx, &mcp.CallToolParams{Name: "preview", Arguments: json.RawMessage(`{"quantity":` + literal + `}`)})
		if err != nil || result == nil || result.IsError {
			t.Fatalf("exact integer %s: %+v %v", literal, result, err)
		}
		reply, err := json.Marshal(result.StructuredContent)
		if err != nil || string(reply) != `{"quantity":12}` {
			t.Errorf("unexpected result for %s: %s %v", literal, reply, err)
		}
	}
	if calls.Load() != 3 {
		t.Fatalf("expected three successful calls, got %d", calls.Load())
	}
}

func newRuntime(t *testing.T) *groot.Runtime {
	t.Helper()
	rt, err := groot.New(groot.Config{Name: "test"}, fault.Catalog{store})
	if err != nil {
		t.Fatal(err)
	}
	return rt
}

type input struct {
	Body struct {
		Quantity int `json:"quantity"`
	}
}

func TestHTTP(t *testing.T) {
	rt := newRuntime(t)
	huma.Post(rt.HTTP, "/order", func(ctx context.Context, in *input) (*struct{}, error) {
		if in.Body.Quantity == 1 {
			return nil, httpx.Public(ctx, fmt.Errorf("private: %w", errStore), errStore)
		}
		return nil, errors.New("private")
	})
	for _, tc := range []struct {
		body   string
		status int
		code   string
	}{
		{`{"quantity":1}`, 503, "orders.store"},
		{`{"quantity":2}`, 500, "groot.internal"},
		{`{"quantity":"private"}`, 422, "groot.invalid_request"},
	} {
		w := httptest.NewRecorder()
		rt.ServeHTTP(w, localRequest("POST", "/order", strings.NewReader(tc.body)))
		if w.Code != tc.status || !strings.Contains(w.Body.String(), tc.code) || strings.Contains(w.Body.String(), "private") {
			t.Errorf("%s returned %d %s", tc.body, w.Code, w.Body)
		}
	}
	for _, path := range []string{"/healthz", "/docs", "/openapi.json", "/openapi.yaml"} {
		w := httptest.NewRecorder()
		rt.ServeHTTP(w, localRequest("GET", path, nil))
		if w.Code != 200 {
			t.Errorf("%s: %d", path, w.Code)
		}
	}
}

func TestMCP(t *testing.T) {
	rt := newRuntime(t)
	type args struct {
		Quantity int `json:"quantity"`
	}
	mcp.AddTool(rt.MCP, &mcp.Tool{Name: "order"}, func(ctx context.Context, _ *mcp.CallToolRequest, in args) (*mcp.CallToolResult, struct{}, error) {
		if in.Quantity == 1 {
			return mcpx.Public(ctx, errStore, errStore), struct{}{}, nil
		}
		return nil, struct{}{}, errors.New("private")
	})
	srv := httptest.NewServer(rt)
	defer srv.Close()
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	client := mcp.NewClient(&mcp.Implementation{Name: "test", Version: "1.0"}, nil)
	cs, err := client.Connect(ctx, &mcp.StreamableClientTransport{Endpoint: srv.URL + "/mcp"}, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer cs.Close()
	for _, tc := range []struct {
		quantity any
		code     string
	}{{1, "orders.store"}, {2, "groot.tool_failed"}, {"private", "groot.invalid_request"}} {
		res, err := cs.CallTool(ctx, &mcp.CallToolParams{Name: "order", Arguments: map[string]any{"quantity": tc.quantity}})
		if err != nil {
			t.Fatal(err)
		}
		body, err := json.Marshal(res)
		if err != nil || !res.IsError || res.Meta[mcpx.CodeKey] != tc.code || bytes.Contains(body, []byte("private")) {
			t.Errorf("unexpected tool failure %s %v", body, err)
		}
	}
}

func TestRunReleasesResourcesOnListenFailure(t *testing.T) {
	t.Setenv("GROOT_MCP_STDIO", "false")
	t.Setenv("GROOT_ADDR", "invalid")
	t.Setenv("GROOT_ENV", "production")
	closed := false
	err := groot.Run(func(cfg groot.Config) (*groot.Runtime, func(), error) {
		rt, err := groot.New(cfg)
		if err != nil {
			t.Fatal(err)
		}
		for _, path := range []string{"/docs", "/openapi.json", "/openapi.yaml"} {
			w := httptest.NewRecorder()
			rt.ServeHTTP(w, localRequest(http.MethodGet, path, nil))
			if w.Code != 404 {
				t.Errorf("docs enabled at %s", path)
			}
		}
		return rt, func() { closed = true }, nil
	})
	if err == nil || !closed {
		t.Fatal("expected listen failure and cleanup")
	}
}

func TestServeCancellation(t *testing.T) {
	rt := newRuntime(t)
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if err := rt.Serve(ctx, l); err != nil {
		t.Fatal(err)
	}
}

func TestRejectInvalidStdioBeforeBuild(t *testing.T) {
	t.Setenv("GROOT_MCP_STDIO", "private")
	err := groot.Run(func(groot.Config) (*groot.Runtime, func(), error) {
		t.Fatal("invalid config reached builder")
		return nil, nil, nil
	})
	if err == nil || !strings.Contains(err.Error(), "GROOT_MCP_STDIO") || strings.Contains(err.Error(), "private") {
		t.Fatalf("unexpected configuration error: %v", err)
	}
}

func TestStdio(t *testing.T) {
	if os.Getenv("GROOT_TEST_STDIO_CHILD") == "1" {
		// Exit explicitly to keep the test runner's PASS line off stdout.
		builds, closes := 0, 0
		var nestedCalls atomic.Int64
		err := groot.Run(func(cfg groot.Config) (*groot.Runtime, func(), error) {
			builds++
			if !cfg.MCPStdio {
				return nil, nil, errors.New("expected stdio")
			}
			rt, err := groot.New(cfg, fault.Catalog{store})
			if err != nil {
				return nil, nil, err
			}
			mcp.AddTool(rt.MCP, &mcp.Tool{Name: "order"}, func(ctx context.Context, _ *mcp.CallToolRequest, _ struct{}) (*mcp.CallToolResult, struct{}, error) {
				return mcpx.Public(ctx, errStore, errStore), struct{}{}, nil
			})
			addNestedInvoiceTool(rt, &nestedCalls)
			return rt, func() { closes++ }, nil
		})
		if err != nil || builds != 1 || closes != 1 || nestedCalls.Load() != 1 {
			fmt.Fprintf(os.Stderr, "Run failed: %v, builds=%d cleanups=%d nested calls=%d\n", err, builds, closes, nestedCalls.Load())
			os.Exit(1)
		}
		os.Exit(0)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, os.Args[0], "-test.run=^TestStdio$")
	// An invalid address makes any attempt to open an HTTP listener fail.
	cmd.Env = append(os.Environ(), "GROOT_TEST_STDIO_CHILD=1", "GROOT_MCP_STDIO=true", "GROOT_ADDR=invalid")
	cmd.Stderr = os.Stderr
	client := mcp.NewClient(&mcp.Implementation{Name: "test", Version: "1.0"}, nil)
	cs, err := client.Connect(ctx, &mcp.CommandTransport{Command: cmd}, nil)
	if err != nil {
		t.Fatal(err)
	}
	res, err := cs.CallTool(ctx, &mcp.CallToolParams{Name: "order", Arguments: struct{}{}})
	assertMCPExactNestedIntegers(t, cs)
	if closeErr := cs.Close(); closeErr != nil {
		t.Fatal(closeErr)
	}
	if err != nil || !res.IsError || res.Meta[mcpx.CodeKey] != "orders.store" {
		t.Fatalf("stdio tool returned %+v, %v", res, err)
	}
	if cmd.ProcessState == nil || !cmd.ProcessState.Success() {
		t.Fatalf("unclean stdio shutdown: %v", cmd.ProcessState)
	}
}

func localRequest(method, target string, body io.Reader) *http.Request {
	request := httptest.NewRequest(method, "http://127.0.0.1"+target, body)
	request.RemoteAddr = "127.0.0.1:1234"
	return request
}
