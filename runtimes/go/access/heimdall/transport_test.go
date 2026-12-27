package heimdallaccess_test

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/danielgtaylor/huma/v2"
	"github.com/modelcontextprotocol/go-sdk/mcp"
	groot "github.com/techsavvyash/groot/runtimes/go"
	"github.com/techsavvyash/groot/runtimes/go/access"
	heimdallaccess "github.com/techsavvyash/groot/runtimes/go/access/heimdall"
	"github.com/techsavvyash/groot/runtimes/go/mcpx"
	heimdall "github.com/techsavvyash/heimdall/sdk/go"
)

const webOrigin = "https://books.example.test"
const publicOp = "operation:documents/share"
const mixedOp = "operation:documents/mixed"

func TestPublicAndBrowserOperations(t *testing.T) {
	_, backend, opts := fixture(t)
	opts.Permissions[publicOp] = heimdallaccess.Public
	opts.Permissions[mixedOp] = heimdallaccess.Public
	opts.SessionCookie = &access.SessionCookie{Name: "__Host-books", Origins: []string{webOrigin}}
	opts.WorkspaceFromRequest = true
	var issued *heimdall.Principal
	calls := 0
	authenticate := backend.Authenticate
	backend.Authenticate = func(ctx context.Context, credential heimdall.SessionCredential) (*heimdall.Principal, error) {
		calls++
		actor, err := authenticate(ctx, credential)
		issued = actor
		return actor, err
	}
	rt, err := groot.New(groot.Config{Access: newPolicy(t, backend, opts)})
	if err != nil {
		t.Fatal(err)
	}
	opts.SessionCookie.Origins[0] = "https://attacker.example.test"
	share := huma.Operation{OperationID: "share", Method: "POST", Path: "/share/{key}", Metadata: map[string]any{"groot.dev/operationId": publicOp}}
	type shareInput struct {
		Key string `path:"key"`
	}
	huma.Register(rt.HTTP, share, func(ctx context.Context, _ *shareInput) (*struct{}, error) {
		if _, ok := access.PrincipalFrom(ctx); ok {
			t.Error("synthetic anonymous identity")
		}
		if _, ok := heimdallaccess.PrincipalFrom(ctx); ok {
			t.Error("public handler received SDK actor")
		}
		if access.Check(ctx, readOp) != access.Unauthenticated {
			t.Error("unauthenticated nested permission")
		}
		return &struct{}{}, nil
	})
	type output struct{ Body string }
	huma.Register(rt.HTTP, huma.Operation{OperationID: "publish", Method: "POST", Path: "/publish", Metadata: map[string]any{"groot.dev/operationId": mixedOp, "groot.dev/uses": []string{publishOp}}},
		func(ctx context.Context, _ *struct{}) (*output, error) {
			actor, ok := heimdallaccess.PrincipalFrom(ctx)
			subject, _ := access.PrincipalFrom(ctx)
			if !ok || actor != issued || subject.Subject != actor.Identity().Subject {
				t.Error("wrong SDK actor")
			}
			return &output{Body: subject.Workspace}, nil
		})
	send := func(path, origin, cookie, bearer, workspace string, status int) string {
		t.Helper()
		r := httptest.NewRequest("POST", path, nil)
		if origin != "" {
			r.Header.Set("Origin", origin)
		}
		if cookie != "" {
			r.Header.Set("Cookie", cookie)
		}
		if bearer != "" {
			r.Header.Set("Authorization", bearer)
		}
		if workspace != "" {
			r.Header.Set("X-Groot-Workspace", workspace)
		}
		w := httptest.NewRecorder()
		rt.ServeHTTP(w, r)
		if w.Code != status {
			t.Errorf("%s: got %d %s, want %d", path, w.Code, w.Body.String(), status)
		}
		return w.Body.String()
	}
	const cookie = "__Host-books=reader"
	send("/share/test", "", "", "", "", 204)
	send("/share/test", webOrigin, "__Host-books=stale", "", "", 204)
	send("/share/test", "", "", "Bearer stale", "", 204)
	send("/publish", "", "", "", "", 401)
	send("/publish", "", cookie, "", "", 403)
	send("/publish", "https://attacker.example.test", cookie, "", "", 403)
	send("/publish", webOrigin, cookie+"; "+cookie, "", "", 401)
	send("/publish", webOrigin, cookie, "Bearer owner", "", 401)
	if calls != 0 {
		t.Fatal("unexpected authentication before admission")
	}
	send("/publish", webOrigin, cookie, "", "north", 403)
	send("/publish", webOrigin, cookie, "", "invalid/workspace", 403)
	if body := send("/publish", webOrigin, cookie, "", "south", 200); !strings.Contains(body, "south") {
		t.Fatal(body)
	}
	send("/publish", "", "", "Bearer owner", "north", 200)
	if calls != 3 {
		t.Fatalf("wanted one SDK lookup per authenticated request, got %d", calls)
	}
	if got := opts.SessionCookie.Set("reader"); !got.HttpOnly || !got.Secure || got.Domain != "" || got.Path != "/" || got.SameSite != http.SameSiteLaxMode || opts.SessionCookie.Set("").MaxAge >= 0 {
		t.Fatal("unsafe session cookie")
	}
	spec := rt.HTTP.OpenAPI()
	if security := spec.Paths["/share/{key}"].Post.Security; security == nil || len(security) != 0 {
		t.Fatal("incorrect public security")
	}
	if sec := spec.Paths["/publish"].Post.Security; len(sec) != 2 || spec.Components.SecuritySchemes["GrootSession"].Name != "__Host-books" {
		t.Fatalf("cookie alternative missing: %+v", sec)
	}
}

func TestPublicToolAndComposedTool(t *testing.T) {
	for _, stdio := range []bool{false, true} {
		t.Run(map[bool]string{true: "stdio", false: "http"}[stdio], func(t *testing.T) {
			_, backend, opts := fixture(t)
			opts.Permissions[publicOp] = heimdallaccess.Public
			opts.Permissions[mixedOp] = heimdallaccess.Public
			rt, err := groot.New(groot.Config{Access: newPolicy(t, backend, opts), MCPStdio: stdio})
			if err != nil {
				t.Fatal(err)
			}
			var count atomic.Int64
			for _, tool := range []*mcp.Tool{
				{Name: "share", Meta: mcp.Meta{"groot.dev/operationId": publicOp}},
				{Name: "mixed", Meta: mcp.Meta{"groot.dev/operationId": mixedOp, "groot.dev/uses": []string{readOp}}},
				{Name: "private", Meta: mcp.Meta{"groot.dev/operationId": publishOp}},
				{Name: "malformed", Meta: mcp.Meta{"groot.dev/operationId": publicOp, "groot.dev/uses": []any{true}}},
				{Name: "documents_share"}, // a fallback name must never grant access
			} {
				mcp.AddTool(rt.MCP, tool, func(ctx context.Context, _ *mcp.CallToolRequest, _ struct{}) (*mcp.CallToolResult, struct{}, error) {
					if _, ok := access.PrincipalFrom(ctx); ok || access.Check(ctx, publishOp) != access.Unauthenticated {
						t.Error("expected a scoped anonymous session")
					}
					count.Add(1)
					return nil, struct{}{}, nil
				})
			}
			ctx, cancel := context.WithTimeout(t.Context(), 8*time.Second)
			defer cancel()
			var clientTransport mcp.Transport
			if stdio {
				a, b := mcp.NewInMemoryTransports()
				server, err := rt.MCP.Connect(ctx, b, nil)
				if err != nil {
					t.Fatal(err)
				}
				defer server.Close()
				clientTransport = a
			} else {
				server := httptest.NewServer(rt)
				defer server.Close()
				clientTransport = &mcp.StreamableClientTransport{Endpoint: server.URL + "/mcp"}
			}
			client, err := mcp.NewClient(&mcp.Implementation{Name: "test", Version: "1"}, nil).Connect(ctx, clientTransport, nil)
			if err != nil {
				t.Fatal(err)
			}
			defer client.Close()
			list, err := client.ListTools(ctx, nil)
			if err != nil || len(list.Tools) != 1 || list.Tools[0].Name != "share" {
				t.Fatalf("unexpected anonymous discovery: %#v %v", list, err)
			}
			meta, _ := json.Marshal(list.Tools[0].Meta["groot.dev/access"])
			if !strings.Contains(string(meta), "public") {
				t.Fatalf("public metadata: %s", meta)
			}
			for _, name := range []string{"share", "private", "mixed", "malformed", "documents_share"} {
				result, err := client.CallTool(ctx, &mcp.CallToolParams{Name: name, Arguments: struct{}{}})
				if err != nil || result == nil || result.IsError != (name != "share") || result.IsError && result.Meta[mcpx.CodeKey] != "groot.unauthenticated" {
					t.Fatalf("tool %s: %+v %v", name, result, err)
				}
			}
			if count.Load() != 1 {
				t.Fatalf("unexpected handler calls: %d", count.Load())
			}
		})
	}
}

func readGrant() heimdallaccess.MCPGrant {
	return heimdallaccess.MCPGrant{SessionHandle: "reader", Issuer: "https://identity.example.test", Subject: "person-1", Workspace: "north", Permissions: []string{"document.read"}}
}

func TestProtectedResourceAndBoundSession(t *testing.T) {
	_, backend, opts := fixture(t)
	opts.MCPResource = &access.MCPResource{Resource: webOrigin + "/mcp", AuthorizationServers: []string{"https://auth.example.test/tenant"}, ScopesSupported: []string{"books.read"}}
	opts.VerifyMCPToken = func(ctx context.Context, token, resource string) (heimdallaccess.MCPGrant, error) {
		if resource != webOrigin+"/mcp" {
			t.Error("wrong resource")
		}
		switch token {
		case "valid.token":
			return readGrant(), nil
		case "passthrough":
			grant := readGrant()
			grant.SessionHandle = token
			return grant, nil
		case "unavailable":
			return heimdallaccess.MCPGrant{}, errors.New("private backend diagnostic")
		default:
			return heimdallaccess.MCPGrant{}, access.ErrUnauthenticated
		}
	}
	policy := newPolicy(t, backend, opts)
	opts.MCPResource.Resource = "https://evil.example.test/mcp"
	opts.MCPResource.AuthorizationServers[0] = "https://evil.example.test"
	rt, err := groot.New(groot.Config{Access: policy})
	if err != nil {
		t.Fatal(err)
	}
	for handle, want := range map[string]access.Decision{"valid.token": access.Allow, "reader": access.Unauthenticated, "passthrough": access.Unauthenticated, "unavailable": access.Unavailable, "": access.Unauthenticated} {
		ctx, status := policy.Verify(t.Context(), access.Credentials{Transport: "mcp", Bearer: handle})
		if want != status {
			t.Fatalf("%q got %v", handle, status)
		}
		if status == access.Allow && access.Check(ctx, readOp) != access.Allow {
			t.Fatal("unexpected denial")
		}
	}
	for _, tc := range []struct {
		method, path, origin string
		status               int
	}{
		{"GET", access.ResourceMetadataPath, "", 200}, {"OPTIONS", access.ResourceMetadataPath, "", 204},
		{"POST", "/mcp", "", 401}, {"POST", "/mcp", "https://wrong.example.test", 403},
	} {
		r := httptest.NewRequest(tc.method, tc.path, nil)
		r.Host = "untrusted.example.test"
		r.Header.Add("X-Forwarded-Host", "evil.example.test")
		if tc.origin != "" {
			r.Header.Set("Origin", tc.origin)
		}
		w := httptest.NewRecorder()
		rt.ServeHTTP(w, r)
		if w.Code != tc.status {
			t.Fatalf("%s: %d %s", tc.path, w.Code, w.Body.String())
		}
		if tc.status == 401 && w.Header().Get("WWW-Authenticate") != "Bearer resource_metadata=\""+webOrigin+access.ResourceMetadataPath+"\"" {
			t.Fatalf("challenge %v", w.Header())
		}
		if tc.status == 200 && (!strings.Contains(w.Body.String(), "auth.example.test/tenant") || strings.Contains(w.Body.String(), "evil") || w.Header().Get("Access-Control-Allow-Origin") != "*") {
			t.Fatal(w.Body.String())
		}
	}
}

func TestMixedOAuthHost(t *testing.T) {
	_, backend, opts := fixture(t)
	opts.Permissions[publicOp] = heimdallaccess.Public
	opts.MCPResource = &access.MCPResource{Resource: webOrigin + "/mcp", AuthorizationServers: []string{"https://auth.example.test"}}
	opts.VerifyMCPToken = func(ctx context.Context, token, resource string) (heimdallaccess.MCPGrant, error) {
		if token == "verified.oauth" {
			return readGrant(), nil
		}
		return heimdallaccess.MCPGrant{}, access.ErrUnauthenticated
	}
	rt, err := groot.New(groot.Config{Access: newPolicy(t, backend, opts)})
	if err != nil {
		t.Fatal(err)
	}
	var calls atomic.Int64
	for _, tool := range []*mcp.Tool{
		{Name: "share", Meta: mcp.Meta{"groot.dev/operationId": publicOp}},
		{Name: "read", Meta: mcp.Meta{"groot.dev/operationId": readOp}},
		{Name: "documents_share"},
		{Name: "broken", Meta: mcp.Meta{"groot.dev/operationId": publicOp, "groot.dev/uses": []any{true}}},
	} {
		mcp.AddTool(rt.MCP, tool, func(ctx context.Context, _ *mcp.CallToolRequest, _ struct{}) (*mcp.CallToolResult, struct{}, error) {
			if _, ok := heimdallaccess.PrincipalFrom(ctx); ok != (tool.Name == "read") {
				t.Error("incorrect actor for " + tool.Name)
			}
			calls.Add(1)
			return nil, struct{}{}, nil
		})
	}
	for _, tc := range []struct {
		name          string
		authenticated bool
		status        int
		denied        bool
	}{
		{"share", false, 200, false}, {"share", true, 200, false},
		{"read", false, 401, true}, {"read", true, 200, false},
		{"documents_share", true, 200, true}, {"broken", true, 200, true},
	} {
		payload := `{"jsonrpc":"2.0","method":"tools/call","id":1,"params":{"name":"` + tc.name + `","arguments":{}}}`
		r := httptest.NewRequest("POST", "/mcp", strings.NewReader(payload))
		r.Header.Set("Content-Type", "application/json")
		r.Header.Set("Accept", "application/json, text/event-stream")
		r.Header.Set("Mcp-Protocol-Version", "2025-11-25")
		if tc.authenticated {
			r.Header.Set("Authorization", "Bearer verified.oauth")
		}
		w := httptest.NewRecorder()
		rt.ServeHTTP(w, r)
		if w.Code != tc.status || tc.status == 401 && !strings.Contains(w.Header().Get("WWW-Authenticate"), "resource_metadata=") || tc.status == 200 && strings.Contains(w.Body.String(), "groot.forbidden") != tc.denied {
			t.Errorf("%+v: %d %s", tc, w.Code, w.Body.String())
		}
	}
	if calls.Load() != 3 {
		t.Errorf("wrong handler count %d", calls.Load())
	}
}

func TestMCPGrantNeverExpandsLinkedAccountAccess(t *testing.T) {
	_, backend, options := fixture(t)
	options.MCPResource = &access.MCPResource{Resource: webOrigin + "/mcp", AuthorizationServers: []string{"https://auth.example.test"}}
	for _, tc := range []struct {
		name  string
		alter func(*heimdallaccess.MCPGrant)
		want  access.Decision
	}{
		{"valid", func(*heimdallaccess.MCPGrant) {}, access.Allow},
		{"wrong issuer", func(g *heimdallaccess.MCPGrant) { g.Issuer = "other" }, access.Unauthenticated},
		{"wrong actor", func(g *heimdallaccess.MCPGrant) { g.Subject = "person-2" }, access.Unauthenticated},
		{"wrong workspace", func(g *heimdallaccess.MCPGrant) { g.Workspace = "south" }, access.Forbidden},
		{"empty grant", func(g *heimdallaccess.MCPGrant) { g.Permissions = nil }, access.InsufficientScope},
		{"unrelated permission", func(g *heimdallaccess.MCPGrant) { g.Permissions = []string{"document.publish"} }, access.InsufficientScope},
		{"invalid permission", func(g *heimdallaccess.MCPGrant) { g.Permissions = []string{"*"} }, access.Unauthenticated},
	} {
		t.Run(tc.name, func(t *testing.T) {
			grant := readGrant()
			tc.alter(&grant)
			options.VerifyMCPToken = func(context.Context, string, string) (heimdallaccess.MCPGrant, error) { return grant, nil }
			policy := newPolicy(t, backend, options)
			ctx, decision := policy.Verify(t.Context(), access.Credentials{Transport: "mcp", Bearer: "verified.oauth"})
			if decision == access.Allow {
				if len(grant.Permissions) > 0 {
					grant.Permissions[0] = "document.read"
				}
				decision = access.Check(ctx, readOp)
			}
			if decision != tc.want {
				t.Fatalf("decision %v, want %v", decision, tc.want)
			}
		})
	}
}

func TestPublicStdioCallDoesNotConsultIdentityProvider(t *testing.T) {
	_, backend, opts := fixture(t)
	opts.Permissions[publicOp] = heimdallaccess.Public
	var lookedUp atomic.Int32
	opts.StdioSession = func(context.Context) (string, error) { lookedUp.Add(1); return "", errors.New("provider offline") }
	rt, err := groot.New(groot.Config{Access: newPolicy(t, backend, opts), MCPStdio: true})
	if err != nil {
		t.Fatal(err)
	}
	mcp.AddTool(rt.MCP, &mcp.Tool{Name: "share", Meta: mcp.Meta{"groot.dev/operationId": publicOp}}, func(ctx context.Context, _ *mcp.CallToolRequest, _ struct{}) (*mcp.CallToolResult, struct{}, error) {
		if _, ok := access.PrincipalFrom(ctx); ok || access.Check(ctx, readOp) != access.Unauthenticated {
			t.Error("public tool acquired actor permissions")
		}
		return nil, struct{}{}, nil
	})
	ctx, cancel := context.WithTimeout(t.Context(), 8*time.Second)
	defer cancel()
	a, b := mcp.NewInMemoryTransports()
	server, err := rt.MCP.Connect(ctx, b, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer server.Close()
	session, err := mcp.NewClient(&mcp.Implementation{Name: "test", Version: "1"}, nil).Connect(ctx, a, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer session.Close()
	result, err := session.CallTool(ctx, &mcp.CallToolParams{Name: "share", Arguments: struct{}{}})
	if err != nil || result == nil || result.IsError || lookedUp.Load() != 0 {
		t.Fatalf("public call: %+v, %v, lookups %d", result, err, lookedUp.Load())
	}
	if list, err := session.ListTools(ctx, nil); err == nil || list != nil {
		t.Errorf("provider outage returned partial list: %+v %v", list, err)
	}
}

func TestLinkedWorkspaceIsUsedOnlyInDynamicModeWithoutADefault(t *testing.T) {
	_, backend, opts := fixture(t)
	opts.MCPResource = &access.MCPResource{Resource: webOrigin + "/mcp", AuthorizationServers: []string{"https://identity.example.test"}}
	opts.VerifyMCPToken = func(context.Context, string, string) (heimdallaccess.MCPGrant, error) {
		g := readGrant()
		g.Workspace = "south"
		return g, nil
	}
	headerless := access.Credentials{Transport: "mcp", Bearer: "access.token"}
	for _, dynamic := range []bool{false, true} {
		opts.WorkspaceFromRequest = dynamic
		if _, decision := newPolicy(t, backend, opts).Verify(t.Context(), headerless); decision != access.Forbidden {
			t.Error("grant overrode configured default")
		}
	}
	opts.Workspace = ""
	policy := newPolicy(t, backend, opts)
	ctx, decision := policy.Verify(t.Context(), headerless)
	actor, ok := access.PrincipalFrom(ctx)
	if decision != access.Allow || !ok || actor.Workspace != "south" || access.Check(ctx, readOp) != access.Allow {
		t.Fatal("expected linked workspace")
	}
	headerless.RequestedWorkspace = "north"
	if _, decision := policy.Verify(t.Context(), headerless); decision != access.Forbidden {
		t.Error("mismatched workspace accepted")
	}
}
