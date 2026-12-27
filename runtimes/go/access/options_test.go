package access_test

import (
	"context"
	"net/http/httptest"
	"testing"

	"github.com/techsavvyash/groot/runtimes/go/access"
)

func TestBrowserSession(t *testing.T) {
	cookie := &access.SessionCookie{Name: "__Host-product", Origins: []string{"https://app.example.test"}}
	policy, err := access.NewScopedPolicy(func(ctx context.Context, _ access.Credentials) (context.Context, access.Principal, access.RequestCheck, error) {
		return ctx, access.Principal{}, nil, access.ErrUnauthenticated
	}, access.Options{SessionCookie: cookie})
	if err != nil {
		t.Fatal(err)
	}
	req := httptest.NewRequest("POST", "/", nil)
	anonymous, _ := policy.BrowserRequest(t.Context(), req)
	if _, err := access.NewSessionCookie(anonymous, "new"); err == nil {
		t.Fatal("no trusted origin during login")
	}
	req.Header.Set("Origin", "https://app.example.test")
	req.Header.Set("Cookie", "unknown=one; __Host-product=expired")
	browser, decision := policy.BrowserRequest(t.Context(), req)
	if handle, ok := access.SessionCookieHandle(browser); decision != access.Allow || !ok || handle != "expired" {
		t.Fatal("missing presented cookie")
	}
	if _, err := access.NewSessionCookie(browser, "not a handle"); err == nil {
		t.Fatal("accepted invalid token")
	}
	if next, err := access.NewSessionCookie(browser, "new"); err != nil || next.Value != "new" || next.Path != "/" || !next.HttpOnly || !next.Secure {
		t.Fatal("unusable session cookie")
	}
	if clear, err := access.NewSessionCookie(browser, ""); err != nil || clear.MaxAge >= 0 {
		t.Fatal("cookie not expired")
	}
	req.Header.Set("Cookie", "__Host-product=not valid")
	if _, decision := policy.BrowserRequest(t.Context(), req); decision != access.Unauthenticated {
		t.Fatal("accepted malformed session handle")
	}
	req.Header.Set("Cookie", "__Host-product=expired")
	req.Header.Set("Sec-Fetch-Site", "cross-site")
	if _, decision := policy.BrowserRequest(t.Context(), req); decision != access.Forbidden {
		t.Fatal("unexpected cross-site session")
	}
}

func TestRejectAmbiguousTransportDeclarations(t *testing.T) {
	const origin = "https://app.example.test"
	for _, value := range []string{"*", "http://app.example.test", "https://x@evil.example.test", "https://x/", "https://x?y", "https://x#z", "https://x\r\nno", "https://UPPER.test", "https://x:443", "https://x:", "https://x:65536", "https://127.1", "https://x..test", "https://x:0"} {
		cookie := access.SessionCookie{Name: "__Host-product", Origins: []string{value}}
		if cookie.Validate() == nil {
			t.Errorf("accepted origin %q", value)
		}
	}
	for _, good := range []string{"https://localhost:9443", "https://127.0.0.1", "https://[::1]:8443", origin} {
		if err := (access.SessionCookie{Name: "__Host-product", Origins: []string{good}}).Validate(); err != nil {
			t.Errorf("rejected trusted origin %q", good)
		}
	}
	for _, r := range []access.MCPResource{
		{Resource: origin + "/mcp", AuthorizationServers: []string{origin + "/issuer/../other"}},
		{Resource: origin + "/mcp"},
		{Resource: origin + "/other", AuthorizationServers: []string{origin}},
		{Resource: origin + "/mcp", AuthorizationServers: []string{"https://a:b@x"}},
		{Resource: origin + "/mcp", AuthorizationServers: []string{origin}, ScopesSupported: []string{"bad scope"}},
	} {
		if r.Validate() == nil {
			t.Fatal("accepted invalid resource")
		}
	}
}
