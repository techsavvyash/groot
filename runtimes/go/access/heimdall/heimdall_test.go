package heimdallaccess_test

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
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
	"github.com/techsavvyash/heimdall/sdk/go/heimdalltest"
)

const (
	readOp    = "operation:documents/read"
	publishOp = "operation:documents/publish"
)

func fixture(t *testing.T) (*heimdalltest.Heimdall, heimdallaccess.Backend, heimdallaccess.Options) {
	t.Helper()
	const manifest = `{
		"schemaVersion": 1, "productId": "documents", "version": 1,
		"clients": {"web":{"redirectUris":["https://documents.example.test/callback"]}},
		"permissions": ["document.read", "document.publish"],
		"roles": {"reader":["document.read"],"owner":["document.read","document.publish"]},
		"ownerRole":"owner","delegation":{"owner":["reader"]}
	}`
	const now = 1800000000000
	sdk, err := heimdalltest.New([]byte(manifest), heimdalltest.Options{
		Issuer: "https://identity.example.test", Environment: "test", PolicyVersion: "v1",
		Clock: func() time.Time { return time.UnixMilli(now) },
		ClientPolicies: []heimdall.ClientPolicy{
			{ClientID: "web", Principals: []string{"human"}, Modes: []string{"independent"}, AllGranted: true},
			{ClientID: "other", Principals: []string{"human"}, Modes: []string{"independent"}, AllGranted: true},
		},
		Identities: []heimdalltest.IdentityFixture{
			{Label: "reader", Subject: "person-1", ClientID: "web", ExpiresAt: now + 60_000},
			{Label: "owner", Subject: "person-2", ClientID: "web", ExpiresAt: now + 60_000},
			{Label: "wrong-client", Subject: "person-1", ClientID: "other", ExpiresAt: now + 60_000},
		},
		Members: []heimdalltest.Membership{
			{WorkspaceID: "north", Subject: "person-1", Roles: []string{"reader"}},
			{WorkspaceID: "north", Subject: "person-2", Roles: []string{"owner"}},
			{WorkspaceID: "south", Subject: "person-1", Roles: []string{"owner"}},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	return sdk, heimdallaccess.Backend{
			Authenticate: func(ctx context.Context, credential heimdall.SessionCredential) (*heimdall.Principal, error) {
				if credential.ClientID != "web" {
					return nil, errors.New("wrong bound client selected")
				}
				return sdk.Authenticate(ctx, credential.Handle)
			},
			Require: func(ctx context.Context, workspace string, principal *heimdall.Principal, permission string) error {
				return sdk.Tenant(workspace).Require(ctx, principal, permission)
			},
		}, heimdallaccess.Options{ClientID: "web", Workspace: "north", Permissions: map[string]string{
			readOp: "document.read", publishOp: "document.publish",
		}}
}

func newPolicy(t *testing.T, backend heimdallaccess.Backend, opts heimdallaccess.Options) *access.Policy {
	t.Helper()
	policy, err := heimdallaccess.NewWithBackend(backend, opts)
	if err != nil {
		t.Fatal(err)
	}
	return policy
}

func TestHeimdallAccessKeepsExactPrincipalPerConcurrentRequest(t *testing.T) {
	_, backend, opts := fixture(t)
	type slotKey struct{}
	var authCount, requires atomic.Int64
	authenticate, require := backend.Authenticate, backend.Require
	backend.Authenticate = func(ctx context.Context, credential heimdall.SessionCredential) (*heimdall.Principal, error) {
		principal, err := authenticate(ctx, credential)
		if slot, ok := ctx.Value(slotKey{}).(**heimdall.Principal); ok {
			*slot = principal
		}
		authCount.Add(1)
		return principal, err
	}
	backend.Require = func(ctx context.Context, workspace string, principal *heimdall.Principal, permission string) error {
		slot, _ := ctx.Value(slotKey{}).(**heimdall.Principal)
		if workspace != "north" || slot == nil || principal != *slot {
			t.Errorf("authorization did not receive this request's exact principal and workspace")
		}
		requires.Add(1)
		return require(ctx, workspace, principal, permission)
	}
	policy := newPolicy(t, backend, opts)
	opts.Permissions[publishOp] = "document.read" // The original mapping is copied.
	opts.Permissions["operation:documents/unknown"] = "document.read"
	var wg sync.WaitGroup
	for index := range 40 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			label, subject, publish := "reader", "person-1", access.Forbidden
			if index%2 == 0 {
				label, subject, publish = "owner", "person-2", access.Allow
			}
			var sdkPrincipal *heimdall.Principal
			ctx, decision := policy.Verify(context.WithValue(t.Context(), slotKey{}, &sdkPrincipal), access.Credentials{Bearer: label})
			if decision != access.Allow {
				t.Errorf("valid scoped session rejected: %v", decision)
				return
			}
			if principal, ok := access.PrincipalFrom(ctx); !ok || principal != (access.Principal{Subject: subject, Workspace: "north"}) {
				t.Errorf("unexpected public principal: %+v", principal)
			}
			if access.Check(ctx, readOp) != access.Allow || access.Check(ctx, readOp) != access.Allow ||
				access.Check(ctx, publishOp) != publish || access.Check(ctx, "operation:documents/unknown") != access.Forbidden {
				t.Error("unexpected scoped permission")
			}
		}()
	}
	wg.Wait()
	if authCount.Load() != 40 || requires.Load() != 80 {
		t.Fatalf("auth=%d require=%d, expected one auth and one check per mapped request operation", authCount.Load(), requires.Load())
	}
}

func TestHeimdallAccessAuthenticationAndReauthorization(t *testing.T) {
	sdk, backend, opts := fixture(t)
	auth := backend.Authenticate
	var called int
	backend.Authenticate = func(ctx context.Context, credential heimdall.SessionCredential) (*heimdall.Principal, error) {
		called++
		return auth(ctx, credential)
	}
	policy := newPolicy(t, backend, opts)
	for _, tc := range []struct {
		credentials access.Credentials
		want        access.Decision
	}{
		{access.Credentials{}, access.Unauthenticated},
		{access.Credentials{Transport: "mcp-stdio"}, access.Unauthenticated},
		{access.Credentials{Bearer: "eyJhbGciOiJSUzI1NiJ9.eyJzdWIiOiIxIn0.signature"}, access.Unauthenticated},
		{access.Credentials{Bearer: "reader", RequestedWorkspace: "south"}, access.Forbidden},
	} {
		if _, got := policy.Verify(t.Context(), tc.credentials); got != tc.want {
			t.Errorf("invalid credential returned %v, want %v", got, tc.want)
		}
	}
	if called != 0 {
		t.Fatal("an invalid credential reached the Heimdall SDK")
	}
	if _, got := policy.Verify(t.Context(), access.Credentials{Bearer: "wrong-client"}); got != access.Forbidden {
		t.Fatalf("mismatched trusted client returned %v", got)
	}
	if _, got := policy.Verify(t.Context(), access.Credentials{Bearer: "missing-label"}); got != access.Unauthenticated {
		t.Fatalf("unknown session returned %v", got)
	}
	cancelled, cancel := context.WithCancel(t.Context())
	cancel()
	if _, got := policy.Verify(cancelled, access.Credentials{Bearer: "reader"}); got != access.Unavailable {
		t.Fatalf("cancelled authentication returned %v", got)
	}
	opts.StdioSession = func(context.Context) (string, error) { return "reader", nil }
	ctx, got := newPolicy(t, backend, opts).Verify(t.Context(), access.Credentials{Transport: "mcp-stdio"})
	if got != access.Allow || access.Check(ctx, readOp) != access.Allow || access.Check(ctx, publishOp) != access.Forbidden {
		t.Fatal("trusted stdio session did not apply workspace permissions")
	}

	for _, dependency := range []heimdalltest.Dependency{heimdalltest.Authorization, heimdalltest.Audit} {
		ctx, got := policy.Verify(t.Context(), access.Credentials{Bearer: "reader"})
		if got != access.Allow {
			t.Fatal(got)
		}
		if err := sdk.SetFailure(dependency, true); err != nil {
			t.Fatal(err)
		}
		if got := access.Check(ctx, readOp); got != access.Unavailable {
			t.Errorf("dependency failure at Require returned %v", got)
		}
		if err := sdk.SetFailure(dependency, false); err != nil {
			t.Fatal(err)
		}
	}

	backend.Require = func(context.Context, string, *heimdall.Principal, string) error {
		return fmt.Errorf("private expired credential: %w", heimdall.ErrUnauthenticated)
	}
	ctx, got = newPolicy(t, backend, opts).Verify(t.Context(), access.Credentials{Bearer: "reader"})
	if got != access.Allow || access.Check(ctx, readOp) != access.Unauthenticated {
		t.Fatal("expiration at Require must prompt reauthentication")
	}
}

func TestHeimdallAccessHTTPRejectionsHaveSafeStatus(t *testing.T) {
	_, backend, opts := fixture(t)
	const secret = "private-upstream-credential"
	require := backend.Require
	var requireErr error
	backend.Require = func(ctx context.Context, workspace string, principal *heimdall.Principal, permission string) error {
		if requireErr != nil {
			return fmt.Errorf("%s: %w", secret, requireErr)
		}
		return require(ctx, workspace, principal, permission)
	}
	policy := newPolicy(t, backend, opts)
	rt, err := groot.New(groot.Config{Access: policy})
	if err != nil {
		t.Fatal(err)
	}
	var handled int
	huma.Register(rt.HTTP, huma.Operation{
		OperationID: "read_document", Method: http.MethodGet, Path: "/read",
		Metadata: map[string]any{"groot.dev/operationId": readOp, "groot.dev/uses": []string{publishOp}},
	}, func(context.Context, *struct{}) (*struct{}, error) {
		handled++
		return &struct{}{}, nil
	})
	for _, tc := range []struct {
		name      string
		bearer    []string
		workspace []string
		err       error
		status    int
		code      string
	}{
		{"missing", nil, nil, nil, 401, "groot.unauthenticated"},
		{"ambiguous bearer", []string{"reader", "owner"}, nil, nil, 401, "groot.unauthenticated"},
		{"ambiguous workspace", []string{"owner"}, []string{"north", "south"}, nil, 403, "groot.forbidden"},
		{"empty explicit workspace", []string{"owner"}, []string{""}, nil, 403, "groot.forbidden"},
		{"composed permission", []string{"reader"}, []string{"north"}, nil, 403, "groot.forbidden"},
		{"reauth", []string{"owner"}, nil, heimdall.ErrUnauthenticated, 401, "groot.unauthenticated"},
		{"dependency failure", []string{"owner"}, nil, heimdall.ErrAuditUnavailable, 503, "groot.access_unavailable"},
		{"unexpected failure", []string{"owner"}, nil, errors.New(secret), 503, "groot.access_unavailable"},
		{"allowed", []string{"owner"}, []string{"north"}, nil, 204, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			requireErr = tc.err
			req := httptest.NewRequest(http.MethodGet, "http://localhost/read", nil)
			for _, handle := range tc.bearer {
				req.Header.Add("Authorization", "Bearer "+handle)
			}
			for _, workspace := range tc.workspace {
				req.Header.Add("X-Groot-Workspace", workspace)
			}
			w := httptest.NewRecorder()
			rt.ServeHTTP(w, req)
			if w.Code != tc.status || !strings.Contains(w.Body.String(), tc.code) || strings.Contains(w.Body.String(), secret) {
				t.Fatalf("unexpected HTTP rejection: %d %s", w.Code, w.Body.String())
			}
			if (w.Header().Get("WWW-Authenticate") == "Bearer") != (tc.status == 401) {
				t.Fatal("Bearer challenge must accompany only HTTP 401")
			}
		})
	}
	if handled != 1 {
		t.Fatalf("expected one authorized handler call, got %d", handled)
	}
}

func TestHeimdallAccessOptionsFailClosed(t *testing.T) {
	_, backend, opts := fixture(t)
	if policy, err := heimdallaccess.New(nil, opts); err == nil || policy != nil {
		t.Fatal("accepted missing client")
	}
	if policy, err := heimdallaccess.NewWithBackend(heimdallaccess.Backend{}, opts); err == nil || policy != nil {
		t.Fatal("accepted incomplete backend")
	}
	for _, change := range []func(*heimdallaccess.Options){
		func(o *heimdallaccess.Options) { o.Workspace = "north/south" },
		func(o *heimdallaccess.Options) { o.ClientID = "invalid client" },
		func(o *heimdallaccess.Options) { o.MCPClientID = "invalid client" },
		func(o *heimdallaccess.Options) { o.MCPClientID = strings.Repeat("x", 129) },
		func(o *heimdallaccess.Options) { o.Permissions = map[string]string{readOp: "private secret mapping"} },
		func(o *heimdallaccess.Options) { o.Permissions = map[string]string{"read": "document.read"} },
	} {
		invalid := opts
		change(&invalid)
		if policy, err := heimdallaccess.NewWithBackend(backend, invalid); err == nil || policy != nil || strings.Contains(err.Error(), "private secret mapping") {
			t.Fatal("invalid options accepted or exposed")
		}
	}
	unbound, err := heimdallaccess.New(&heimdall.Client{}, opts)
	if err != nil {
		t.Fatal(err)
	}
	if _, got := unbound.Verify(t.Context(), access.Credentials{Bearer: strings.Repeat("x", 43)}); got != access.Unavailable {
		t.Fatal("unbound SDK client did not fail closed")
	}
}

func TestHeimdallAccessMCPStdioUsesPerRequestSessions(t *testing.T) {
	_, backend, opts := fixture(t)
	for _, tc := range []struct {
		label string
		code  string
	}{
		{"", "groot.unauthenticated"},
		{"reader", "groot.forbidden"},
		{"owner", ""},
	} {
		t.Run(tc.label, func(t *testing.T) {
			if tc.label != "" {
				opts.StdioSession = func(context.Context) (string, error) { return tc.label, nil }
			}
			rt, err := groot.New(groot.Config{Access: newPolicy(t, backend, opts), MCPStdio: true})
			if err != nil {
				t.Fatal(err)
			}
			var calls atomic.Int64
			mcp.AddTool(rt.MCP, &mcp.Tool{
				Name: "read_document", Meta: mcp.Meta{"groot.dev/operationId": readOp, "groot.dev/uses": []string{publishOp}},
			}, func(ctx context.Context, _ *mcp.CallToolRequest, _ struct{}) (*mcp.CallToolResult, struct{}, error) {
				calls.Add(1)
				if actor, ok := access.PrincipalFrom(ctx); !ok || actor.Subject != "person-2" || actor.Workspace != "north" {
					return nil, struct{}{}, errors.New("missing scoped principal")
				}
				return nil, struct{}{}, nil
			})
			ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
			defer cancel()
			clientTransport, serverTransport := mcp.NewInMemoryTransports()
			server, err := rt.MCP.Connect(ctx, serverTransport, nil)
			if err != nil {
				t.Fatal(err)
			}
			defer server.Close()
			client := mcp.NewClient(&mcp.Implementation{Name: "test", Version: "1"}, nil)
			connection, err := client.Connect(ctx, clientTransport, nil)
			if err != nil {
				t.Fatal(err)
			}
			defer connection.Close()
			result, err := connection.CallTool(ctx, &mcp.CallToolParams{Name: "read_document", Arguments: struct{}{}})
			if err != nil || result == nil {
				t.Fatalf("unexpected MCP response: %v", err)
			}
			if tc.code == "" {
				if result.IsError || calls.Load() != 1 {
					t.Fatalf("allowed MCP result=%+v, calls=%d", result, calls.Load())
				}
			} else if !result.IsError || result.Meta[mcpx.CodeKey] != tc.code || calls.Load() != 0 {
				t.Fatalf("rejected MCP result=%+v, calls=%d", result, calls.Load())
			}
		})
	}
}

func TestHeimdallMustRejectsInvalidPolicyWithoutLeakingCause(t *testing.T) {
	_, backend, opts := fixture(t)
	valid := newPolicy(t, backend, opts)
	if got := heimdallaccess.Must(valid, nil); got != valid {
		t.Fatal("Must changed the validated policy")
	}
	for _, tc := range []struct {
		policy *access.Policy
		err    error
	}{
		{nil, nil},
		{&access.Policy{}, nil},
		{valid, errors.New("private error containing a credential")},
	} {
		func() {
			defer func() {
				if got := recover(); got != "invalid Heimdall access policy" {
					t.Errorf("expected fixed panic, got %v", got)
				}
			}()
			heimdallaccess.Must(tc.policy, tc.err)
		}()
	}
}

func TestHeimdallAccessBindsMCPClientFromServerOptions(t *testing.T) {
	sdk, backend, opts := fixture(t)
	for _, tc := range []struct {
		name, transport, override, handle, client string
		decision                                  access.Decision
	}{
		{"HTTP uses default", "http", "other", "reader", "web", access.Allow},
		{"HTTP denies MCP actor", "http", "other", "wrong-client", "web", access.Forbidden},
		{"MCP falls back", "mcp", "", "reader", "web", access.Allow},
		{"MCP uses override", "mcp", "other", "wrong-client", "other", access.Allow},
		{"MCP denies HTTP actor with same subject", "mcp", "other", "reader", "other", access.Forbidden},
		{"stdio falls back", "mcp-stdio", "", "reader", "web", access.Allow},
		{"stdio uses override", "mcp-stdio", "other", "wrong-client", "other", access.Allow},
		{"stdio denies HTTP actor with same subject", "mcp-stdio", "other", "reader", "other", access.Forbidden},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var used heimdall.SessionCredential
			backend.Authenticate = func(ctx context.Context, credential heimdall.SessionCredential) (*heimdall.Principal, error) {
				used = credential
				return sdk.Authenticate(ctx, credential.Handle)
			}
			options := opts
			options.MCPClientID = tc.override
			request := access.Credentials{Transport: tc.transport, Bearer: tc.handle, RequestedWorkspace: "north"}
			if tc.transport == "mcp-stdio" {
				request.Bearer = ""
				options.StdioSession = func(context.Context) (string, error) { return tc.handle, nil }
			}
			ctx, got := newPolicy(t, backend, options).Verify(t.Context(), request)
			if got != tc.decision {
				t.Fatalf("authentication decision = %v, want %v", got, tc.decision)
			}
			if want := (heimdall.SessionCredential{ClientID: tc.client, Handle: tc.handle}); used != want {
				t.Fatalf("session credential = %+v, want %+v", used, want)
			}
			if got == access.Allow {
				actor, ok := access.PrincipalFrom(ctx)
				if !ok || actor != (access.Principal{Subject: "person-1", Workspace: "north"}) ||
					access.Check(ctx, readOp) != access.Allow {
					t.Fatalf("unexpected workspace permission or identity: %+v", actor)
				}
			} else if _, verified := access.PrincipalFrom(ctx); verified {
				t.Fatal("mismatched client established a request identity")
			}
		})
	}
}
