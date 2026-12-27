package heimdallaccess

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/techsavvyash/groot/runtimes/go/access"
)

const (
	testIssuer   = "https://identity.example.test"
	testAudience = "https://books.example.test/mcp"
	testToken    = "opaque.token_123"
)

func introspectionFixture(endpoint string) (access.MCPResource, MCPIntrospection) {
	return access.MCPResource{
			Resource: testAudience, AuthorizationServers: []string{testIssuer},
			ScopesSupported: []string{"books.read", "books.write", "books.delete", "books.advertised"},
		}, MCPIntrospection{
			Issuer: testIssuer, Endpoint: endpoint,
			ClientID: "resource+id:service", ClientSecret: "secret +:value%/",
			AllowedClients: []string{"tool-client"},
			ScopePermissions: map[string][]string{
				"books.read":   {"books.read", "books.summary"},
				"books.write":  {"books.summary", "books.update"},
				"books.delete": {"books.delete"},
			},
		}
}

func activeIntrospection() map[string]any {
	now := time.Now().Unix()
	return map[string]any{
		"active": true, "iss": testIssuer, "sub": "external-user", "client_id": "tool-client",
		"aud": []string{"https://another.example.test", testAudience}, "token_type": "bEaReR",
		"token_use": "access", "exp": now + 60, "iat": now - 10, "nbf": now - 5,
		"scope": "books.read books.write books.read books.unmapped",
	}
}

func testLinkedSession(context.Context, OAuthIdentity) (LinkedSession, error) {
	return LinkedSession{SessionHandle: "bound-session", Issuer: "https://heimdall.example.test", Subject: "local-user", Workspace: "north"}, nil
}

func TestMCPIntrospectorUsesTLSAndChecksEveryRequest(t *testing.T) {
	var requests, links atomic.Int32
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, request *http.Request) {
		handled := requests.Add(1)
		if request.TLS == nil || request.Method != "POST" || request.URL.Path != "/introspection" ||
			request.URL.RawQuery != "" || request.Header.Get("Content-Type") != "application/x-www-form-urlencoded" ||
			request.Header.Get("Accept") != "application/json" || request.Header.Get("Cache-Control") != "no-store" {
			t.Errorf("unexpected introspection request: %s %s", request.Method, request.URL.Path)
		}
		user, secret, ok := request.BasicAuth()
		if !ok || user != "resource%2Bid%3Aservice" || secret != "secret+%2B%3Avalue%25%2F" {
			t.Error("expected form-encoded client_secret_basic credentials")
		}
		if err := request.ParseForm(); err != nil || request.PostForm.Get("token") != testToken ||
			request.PostForm.Get("token_type_hint") != "access_token" || len(request.PostForm) != 2 {
			t.Error("expected token and access token hint in the form only")
		}
		w.Header().Set("Content-Type", "application/json")
		response := activeIntrospection()
		if handled == 3 {
			response = map[string]any{"active": false}
		}
		_ = json.NewEncoder(w).Encode(response)
	}))
	defer server.Close()

	resource, options := introspectionFixture(server.URL + "/introspection")
	verify, err := newMCPIntrospector(resource, options, func(ctx context.Context, identity OAuthIdentity) (LinkedSession, error) {
		links.Add(1)
		deadline, ok := ctx.Deadline()
		if !ok || time.Until(deadline) > 5*time.Second {
			t.Error("introspection and linking must share a bounded context")
		}
		expected := OAuthIdentity{
			Issuer: testIssuer, Subject: "external-user", ClientID: "tool-client",
			Scopes: []string{"books.read", "books.write", "books.unmapped"},
		}
		if !reflect.DeepEqual(identity, expected) {
			t.Errorf("unexpected OAuth identity: %+v", identity)
		}
		identity.Scopes[0] = "books.delete"
		return testLinkedSession(ctx, identity)
	}, server.Client().Transport)
	if err != nil {
		t.Fatal(err)
	}
	options.AllowedClients[0] = "wrong-client"
	options.ScopePermissions["books.read"][0] = "wrong.permission"
	delete(options.ScopePermissions, "books.write")
	resource.AuthorizationServers[0] = "https://other.example.test"
	for range 2 {
		grant, err := verify(t.Context(), testToken, testAudience)
		want := MCPGrant{
			SessionHandle: "bound-session", Issuer: "https://heimdall.example.test", Subject: "local-user",
			Workspace: "north", Permissions: []string{"books.read", "books.summary", "books.update"},
		}
		if err != nil || !reflect.DeepEqual(grant, want) {
			t.Fatalf("grant = %+v, err = %v", grant, err)
		}
		grant.Permissions[0] = "wrong.permission"
	}
	if _, err := verify(t.Context(), testToken, testAudience); err != access.ErrUnauthenticated {
		t.Fatalf("revoked token = %v", err)
	}
	for _, invalid := range []struct{ token, audience string }{
		{testToken, testAudience + "/"}, {"", testAudience}, {"token with spaces", testAudience},
		{strings.Repeat("x", 16385), testAudience},
	} {
		if _, err := verify(t.Context(), invalid.token, invalid.audience); err != access.ErrUnauthenticated {
			t.Fatalf("invalid credentials = %v", err)
		}
	}
	if requests.Load() != 3 || links.Load() != 2 {
		t.Fatalf("expected three introspections and two links, got %d and %d", requests.Load(), links.Load())
	}
}

type introspectionRoundTripper func(*http.Request) (*http.Response, error)

func (transport introspectionRoundTripper) RoundTrip(request *http.Request) (*http.Response, error) {
	return transport(request)
}

func TestMCPIntrospectorRejectsInvalidClaimsBeforeLinking(t *testing.T) {
	cases := []struct {
		name, claim string
		value       any
		rawSuffix   string
	}{
		{name: "inactive", claim: "active", value: false},
		{name: "non-boolean active", claim: "active", value: "true"},
		{name: "wrong issuer", claim: "iss", value: "https://elsewhere.example.test"},
		{name: "wrong audience", claim: "aud", value: []string{"https://elsewhere.example.test/mcp"}},
		{name: "non-string audience member", claim: "aud", value: []any{testAudience, 1}},
		{name: "missing subject", claim: "sub", value: nil},
		{name: "empty subject", claim: "sub", value: " "},
		{name: "unpaired high surrogate", claim: "sub", value: json.RawMessage(`"\ud800"`)},
		{name: "unpaired low surrogate", claim: "sub", value: json.RawMessage(`"\udc00"`)},
		{name: "wrong client", claim: "client_id", value: "unknown"},
		{name: "wrong token type", claim: "token_type", value: "DPoP"},
		{name: "wrong token use", claim: "token_use", value: "refresh"},
		{name: "malformed token use", claim: "token_use", value: []string{"access"}},
		{name: "sender constrained", claim: "cnf", value: nil},
		{name: "expired", claim: "exp", value: time.Now().Unix() - 1},
		{name: "fractional expiration", claim: "exp", value: json.Number("9999999999.5")},
		{name: "non-integer expiration", claim: "exp", value: json.Number("1e10")},
		{name: "future iat", claim: "iat", value: time.Now().Unix() + 60},
		{name: "future nbf", claim: "nbf", value: time.Now().Unix() + 60},
		{name: "malformed issued at", claim: "iat", value: nil},
		{name: "array scope", claim: "scope", value: []string{"books.read"}},
		{name: "malformed scope", claim: "scope", value: "books.read\tbooks.write"},
		{name: "empty scope token", claim: "scope", value: "books.read  books.write"},
		{name: "duplicate claim", rawSuffix: `,"\u0061ctive":true}`},
		{name: "duplicate nested key", rawSuffix: `,"extension":{"id":1,"id":2}}`},
		{name: "trailing document", rawSuffix: `}{}`},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			claims := activeIntrospection()
			if tc.claim != "" {
				claims[tc.claim] = tc.value
			}
			data, err := json.Marshal(claims)
			if err != nil {
				t.Fatal(err)
			}
			if tc.rawSuffix != "" {
				data = append(data[:len(data)-1], tc.rawSuffix...)
			}
			resource, options := introspectionFixture("https://introspection.example.test")
			verify, err := newMCPIntrospector(resource, options, func(context.Context, OAuthIdentity) (LinkedSession, error) {
				t.Error("linked an invalid token")
				return LinkedSession{}, nil
			}, introspectionRoundTripper(func(*http.Request) (*http.Response, error) {
				return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader(string(data)))}, nil
			}))
			if err != nil {
				t.Fatal(err)
			}
			if _, err := verify(t.Context(), testToken, testAudience); err != access.ErrUnauthenticated {
				t.Fatalf("error = %v", err)
			}
		})
	}
}

func TestMCPIntrospectorEmptyGrantAndLinkErrors(t *testing.T) {
	for _, tc := range []struct {
		name      string
		linkError error
		session   LinkedSession
		want      error
	}{
		{name: "empty grant", session: LinkedSession{"bound-session", testIssuer, "local-user", "north"}},
		{name: "missing link", linkError: fmt.Errorf("private upstream detail: %w", access.ErrUnauthenticated), want: access.ErrUnauthenticated},
		{name: "link unavailable", linkError: errors.New("private upstream detail"), want: errUnavailable},
		{name: "invalid link", session: LinkedSession{"", testIssuer, "local-user", "north"}, want: access.ErrUnauthenticated},
		{name: "same token as returned handle", session: LinkedSession{"oauth-token", testIssuer, "local-user", "north"}, want: access.ErrUnauthenticated},
	} {
		t.Run(tc.name, func(t *testing.T) {
			claims := activeIntrospection()
			delete(claims, "scope")
			claims["aud"] = testAudience
			claims["sub"] = json.RawMessage(`"external-\ud83d\ude80"`)
			data, _ := json.Marshal(claims)
			resource, options := introspectionFixture("https://introspection.example.test")
			verify, err := newMCPIntrospector(resource, options, func(_ context.Context, identity OAuthIdentity) (LinkedSession, error) {
				if len(identity.Scopes) != 0 {
					t.Error("absent scope claim must grant no scopes")
				}
				if identity.Subject != "external-🚀" {
					t.Error("valid Unicode subject did not survive decoding")
				}
				return tc.session, tc.linkError
			}, introspectionRoundTripper(func(*http.Request) (*http.Response, error) {
				return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader(string(data)))}, nil
			}))
			if err != nil {
				t.Fatal(err)
			}
			grant, err := verify(t.Context(), "oauth-token", testAudience)
			if err != tc.want || len(grant.Permissions) != 0 || err == nil && grant.SessionHandle != tc.session.SessionHandle {
				t.Fatalf("grant = %+v, err = %v", grant, err)
			}
		})
	}
}

func TestMCPIntrospectorRedactsUnavailableEndpoint(t *testing.T) {
	for _, tc := range []struct {
		name      string
		transport introspectionRoundTripper
	}{
		{"provider rejects client", func(*http.Request) (*http.Response, error) {
			return &http.Response{StatusCode: http.StatusUnauthorized, Body: io.NopCloser(strings.NewReader("private provider output"))}, nil
		}},
		{"transport error", func(*http.Request) (*http.Response, error) {
			return nil, errors.New("private upstream detail")
		}},
		{"oversize streamed response", func(*http.Request) (*http.Response, error) {
			return &http.Response{StatusCode: http.StatusOK, ContentLength: -1, Body: io.NopCloser(strings.NewReader(strings.Repeat(" ", introspectionLimit+1)))}, nil
		}},
		{"caller cancellation", func(request *http.Request) (*http.Response, error) {
			<-request.Context().Done()
			return nil, request.Context().Err()
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			resource, options := introspectionFixture("https://introspection.example.test")
			verify, err := newMCPIntrospector(resource, options, testLinkedSession, tc.transport)
			if err != nil {
				t.Fatal(err)
			}
			ctx := t.Context()
			if tc.name == "caller cancellation" {
				request, cancel := context.WithTimeout(ctx, 5*time.Millisecond)
				defer cancel()
				ctx = request
			}
			if _, err := verify(ctx, testToken, testAudience); err != errUnavailable {
				t.Fatalf("error = %v", err)
			}
		})
	}
}

func TestMCPIntrospectorDoesNotFollowRedirects(t *testing.T) {
	var reached atomic.Bool
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, request *http.Request) {
		if request.URL.Path == "/redirected" {
			reached.Store(true)
			return
		}
		http.Redirect(w, request, "/redirected", http.StatusTemporaryRedirect)
	}))
	defer server.Close()
	resource, options := introspectionFixture(server.URL)
	verify, err := newMCPIntrospector(resource, options, testLinkedSession, server.Client().Transport)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := verify(t.Context(), testToken, testAudience); err != errUnavailable || reached.Load() {
		t.Fatalf("redirected = %v, error = %v", reached.Load(), err)
	}
}

func TestMCPIntrospectorValidatesConfiguration(t *testing.T) {
	for _, tc := range []struct {
		name string
		edit func(*MCPIntrospection)
	}{
		{"plaintext endpoint", func(c *MCPIntrospection) { c.Endpoint = "http://provider.example.test" }},
		{"query", func(c *MCPIntrospection) { c.Endpoint += "?private=value" }},
		{"empty query", func(c *MCPIntrospection) { c.Endpoint += "?" }},
		{"fragment", func(c *MCPIntrospection) { c.Endpoint += "#fragment" }},
		{"invalid port", func(c *MCPIntrospection) { c.Endpoint += ":65536" }},
		{"userinfo", func(c *MCPIntrospection) { c.Endpoint = "https://private:credential@provider.example.test" }},
		{"unknown issuer", func(c *MCPIntrospection) { c.Issuer = "https://elsewhere.example.test" }},
		{"invalid client credentials", func(c *MCPIntrospection) { c.ClientSecret = "private\nvalue" }},
		{"missing allowed clients", func(c *MCPIntrospection) { c.AllowedClients = nil }},
		{"missing mapped scopes", func(c *MCPIntrospection) { c.ScopePermissions = nil }},
		{"scope not advertised", func(c *MCPIntrospection) { c.ScopePermissions["private.scope"] = []string{"books.read"} }},
		{"empty permission list", func(c *MCPIntrospection) { c.ScopePermissions["books.read"] = nil }},
		{"public marker as permission", func(c *MCPIntrospection) { c.ScopePermissions["books.read"] = []string{Public} }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			resource, options := introspectionFixture("https://introspection.example.test")
			tc.edit(&options)
			if _, err := NewMCPIntrospector(resource, options, testLinkedSession); err != errInvalidIntrospection {
				t.Fatalf("error = %v", err)
			}
		})
	}
}
