package groot_test

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/danielgtaylor/huma/v2"
	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/techsavvyash/groot/runtimes/go"
	"github.com/techsavvyash/groot/runtimes/go/access"
	"github.com/techsavvyash/groot/runtimes/go/mcpx"
)

func TestLoopbackIsNotAProxyTrustPolicy(t *testing.T) {
	rt := newRuntime(t)
	huma.Get(rt.HTTP, "/quote", func(context.Context, *struct{}) (*struct{}, error) { return &struct{}{}, nil })
	for _, test := range []struct {
		name, peer, host, forwarded, origin string
		status                              int
	}{
		{name: "direct loopback", peer: "127.0.0.1:10000", host: "localhost:8080", status: 204},
		{name: "ipv6 loopback", peer: "[::1]:10000", host: "[::1]:8080", status: 204},
		{name: "nonlocal peer", peer: "192.0.2.12:10000", host: "localhost:8080", forwarded: "for=127.0.0.1", status: 401},
		{name: "reverse proxy", peer: "127.0.0.1:10000", host: "localhost:8080", forwarded: "for=203.0.113.4", status: 401},
		{name: "external host", peer: "127.0.0.1:10000", host: "example.net", status: 401},
		{name: "cross origin", peer: "127.0.0.1:10000", host: "localhost:8080", origin: "https://example.net", status: 401},
	} {
		t.Run(test.name, func(t *testing.T) {
			w := httptest.NewRecorder()
			req := localRequest("GET", "/quote", nil)
			req.RemoteAddr, req.Host = test.peer, test.host
			if test.forwarded != "" {
				req.Header.Set("Forwarded", test.forwarded)
			}
			if test.origin != "" {
				req.Header.Set("Origin", test.origin)
			}
			rt.ServeHTTP(w, req)
			if w.Code != test.status {
				t.Fatalf("got %d, want %d: %s", w.Code, test.status, w.Body.String())
			}
			if challenge := w.Header().Get("WWW-Authenticate"); challenge != "" {
				t.Errorf("a local-only service cannot accept the advertised challenge %q", challenge)
			}
		})
	}
	t.Setenv("GROOT_MCP_STDIO", "false")
	t.Setenv("GROOT_ADDR", "0.0.0.0:0")
	var cleaned bool
	err := groot.Run(func(cfg groot.Config) (*groot.Runtime, func(), error) {
		rt, err := groot.New(cfg)
		return rt, func() { cleaned = true }, err
	})
	if err == nil || !strings.Contains(err.Error(), "explicit access policy") || !cleaned {
		t.Fatalf("wildcard listener started without access policy or cleanup: %v %v", err, cleaned)
	}
}

type authenticatedHTTP struct{ bearer string }

func (a authenticatedHTTP) RoundTrip(request *http.Request) (*http.Response, error) {
	request = request.Clone(request.Context())
	request.Header.Set("Authorization", "Bearer "+a.bearer)
	request.Header.Set("X-Groot-Workspace", "unverified-workspace")
	return http.DefaultTransport.RoundTrip(request)
}

func TestVerifiedPrincipalAndComposedToolPermissions(t *testing.T) {
	const quote = "operation:shipping/quote"
	const estimate = "operation:shipping/estimate"
	const compare = "operation:shipping/compare"
	policy := access.Policy{
		Authenticate: func(_ context.Context, c access.Credentials) (access.Principal, error) {
			switch c.Bearer {
			case "reader", "full":
				return access.Principal{Subject: c.Bearer, Workspace: "verified"}, nil
			case "outage":
				return access.Principal{}, errors.New("private auth dependency")
			default:
				return access.Principal{}, access.ErrUnauthenticated
			}
		},
		Authorize: func(_ context.Context, actor access.Principal, operation string) (bool, error) {
			return actor.Workspace == "verified" && (operation == compare || operation == quote || (operation == estimate && actor.Subject == "full")), nil
		},
	}
	rt, err := groot.New(groot.Config{Name: "shipping", Access: &policy})
	if err != nil {
		t.Fatal(err)
	}
	var called atomic.Int32
	type input struct {
		Workspace string `json:"workspace"`
	}
	type output struct {
		Workspace string `json:"workspace"`
	}
	mcp.AddTool(rt.MCP, &mcp.Tool{
		Name: "shipping_compare",
		Meta: mcp.Meta{"groot.dev/operationId": compare, "groot.dev/uses": []string{quote, estimate}},
	}, func(ctx context.Context, _ *mcp.CallToolRequest, _ input) (*mcp.CallToolResult, output, error) {
		called.Add(1)
		actor, ok := access.PrincipalFrom(ctx)
		if !ok {
			return nil, output{}, errors.New("missing principal")
		}
		return nil, output{actor.Workspace}, nil
	})
	huma.Register(rt.HTTP, huma.Operation{OperationID: "shipping_quote", Method: "GET", Path: "/quote"}, func(ctx context.Context, _ *struct{}) (*struct{ Body output }, error) {
		actor, _ := access.PrincipalFrom(ctx)
		return &struct{ Body output }{output{actor.Workspace}}, nil
	})
	server := httptest.NewServer(rt)
	defer server.Close()
	for _, test := range []struct {
		token  string
		status int
	}{{"", 401}, {"outage", 503}, {"reader", 200}} {
		req, _ := http.NewRequest("GET", server.URL+"/quote", nil)
		if test.token != "" {
			req.Header.Set("Authorization", "Bearer "+test.token)
		}
		response, err := server.Client().Do(req)
		if err != nil {
			t.Fatal(err)
		}
		if response.StatusCode != test.status {
			t.Fatalf("HTTP %s: got %d, want %d", test.token, response.StatusCode, test.status)
		}
		wantChallenge := ""
		if test.status == http.StatusUnauthorized {
			wantChallenge = "Bearer"
		}
		if got := response.Header.Get("WWW-Authenticate"); got != wantChallenge {
			t.Errorf("HTTP %d: challenge %q, want %q", test.status, got, wantChallenge)
		}
		_ = response.Body.Close()
	}
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	for _, token := range []string{"reader", "full"} {
		session, err := mcp.NewClient(&mcp.Implementation{Name: "test", Version: "1"}, nil).Connect(ctx, &mcp.StreamableClientTransport{
			Endpoint: server.URL + "/mcp", HTTPClient: &http.Client{Transport: authenticatedHTTP{bearer: token}},
		}, nil)
		if err != nil {
			t.Fatal(err)
		}
		list, err := session.ListTools(ctx, nil)
		if err != nil {
			t.Fatal(err)
		}
		result, err := session.CallTool(ctx, &mcp.CallToolParams{Name: "shipping_compare", Arguments: input{Workspace: "spoofed"}})
		if err != nil {
			t.Fatal(err)
		}
		if token == "reader" {
			if len(list.Tools) != 0 || !result.IsError || result.Meta[mcpx.CodeKey] != "groot.forbidden" || called.Load() != 0 {
				t.Fatalf("one missing use-case permission still exposed or invoked the tool: %+v %+v (%d calls)", list, result, called.Load())
			}
		} else if len(list.Tools) != 1 || result.IsError || !strings.Contains(fmt.Sprint(result.StructuredContent), "verified") ||
			strings.Contains(fmt.Sprint(result.StructuredContent), "spoofed") || called.Load() != 1 {
			t.Fatalf("authorized composed operation failed: %+v %+v (%d calls)", list, result, called.Load())
		}
		_ = session.Close()
	}
}

func TestRequestLimitsAndReadiness(t *testing.T) {
	var dependency atomic.Bool
	var calls atomic.Int32
	rt, err := groot.New(groot.Config{
		Limits: groot.Limits{BodyBytes: 16, Concurrent: 1, RequestTimeout: 80 * time.Millisecond},
		Readiness: []groot.ReadyCheck{func(context.Context) error {
			if dependency.Load() {
				return nil
			}
			return errors.New("private dependency endpoint")
		}},
	})
	if err != nil {
		t.Fatal(err)
	}
	started := make(chan struct{}, 1)
	huma.Get(rt.HTTP, "/slow", func(ctx context.Context, _ *struct{}) (*struct{}, error) {
		started <- struct{}{}
		<-ctx.Done()
		return nil, ctx.Err()
	})
	huma.Post(rt.HTTP, "/body", func(_ context.Context, _ *struct{ Body struct{ Value string } }) (*struct{}, error) {
		calls.Add(1)
		return &struct{}{}, nil
	})
	check := func(path string, status int) {
		t.Helper()
		w := httptest.NewRecorder()
		rt.ServeHTTP(w, localRequest("GET", path, nil))
		if w.Code != status || strings.Contains(w.Body.String(), "private dependency") {
			t.Fatalf("%s: %d %s", path, w.Code, w.Body.String())
		}
	}
	check("/healthz", 200)
	check("/readyz", 503)
	dependency.Store(true)
	check("/readyz", 200)
	w := httptest.NewRecorder()
	large := localRequest("POST", "/body", strings.NewReader(strings.Repeat("private", 10)))
	large.ContentLength = -1
	rt.ServeHTTP(w, large)
	if w.Code != http.StatusRequestEntityTooLarge || calls.Load() != 0 || strings.Contains(w.Body.String(), "private") {
		t.Fatalf("oversized input entered handler: %d %s", w.Code, w.Body.String())
	}
	done := make(chan struct{})
	go func() { defer close(done); rt.ServeHTTP(httptest.NewRecorder(), localRequest("GET", "/slow", nil)) }()
	select {
	case <-started:
	case <-time.After(time.Second):
		t.Fatal("request never entered handler")
	}
	check("/slow", 429)
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("request deadline did not cancel the admitted handler")
	}
}

func TestDrainCancelsOnlyAfterGrace(t *testing.T) {
	ctx, stop := context.WithCancel(t.Context())
	defer stop()
	rt, err := groot.New(groot.Config{Limits: groot.Limits{DrainTimeout: 40 * time.Millisecond, RequestTimeout: time.Second}})
	if err != nil {
		t.Fatal(err)
	}
	entered, completed := make(chan struct{}), make(chan struct{})
	huma.Get(rt.HTTP, "/wait", func(ctx context.Context, _ *struct{}) (*struct{}, error) {
		close(entered)
		<-ctx.Done()
		close(completed)
		return nil, ctx.Err()
	})
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()
	exited := make(chan error, 1)
	go func() { exited <- rt.Serve(ctx, listener) }()
	clientDone := make(chan struct{})
	go func() {
		defer close(clientDone)
		client := &http.Client{Timeout: 2 * time.Second}
		response, err := client.Get("http://" + listener.Addr().String() + "/wait")
		if err == nil {
			_ = response.Body.Close()
		}
	}()
	select {
	case <-entered:
	case <-time.After(time.Second):
		t.Fatal("operation did not enter")
	}
	stop()
	select {
	case <-completed:
		t.Fatal("request canceled before drain deadline")
	case <-time.After(10 * time.Millisecond):
	}
	w := httptest.NewRecorder()
	rt.ServeHTTP(w, localRequest("GET", "/readyz", nil))
	if w.Code != 503 {
		t.Fatalf("runtime stayed ready during drain: %d", w.Code)
	}
	select {
	case err := <-exited:
		if !errors.Is(err, context.DeadlineExceeded) {
			t.Fatalf("expected drain deadline, got %v", err)
		}
	case <-time.After(time.Second):
		t.Fatal("drain never completed")
	}
	select {
	case <-completed:
	case <-time.After(time.Second):
		t.Fatal("operation was not canceled after grace")
	}
	<-clientDone
}
