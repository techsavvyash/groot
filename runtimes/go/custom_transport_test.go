package groot

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/techsavvyash/groot/runtimes/go/access"
	"github.com/techsavvyash/groot/runtimes/go/transport"
)

func TestPublicCustomTransportChecksTheMatchedRoute(t *testing.T) {
	const hook = "operation:payments/notify"
	const manage = "operation:payments/manage"
	var authentications, deliveries int
	policy, err := access.NewScopedPolicy(func(ctx context.Context, _ access.Credentials) (context.Context, access.Principal, access.RequestCheck, error) {
		authentications++
		return ctx, access.Principal{}, nil, access.ErrUnauthenticated
	}, access.Options{PublicOperations: []string{hook}})
	if err != nil {
		t.Fatal(err)
	}
	rt, err := New(Config{Access: policy})
	if err != nil {
		t.Fatal(err)
	}
	webhook := transport.Custom("webhook", func(host transport.Host) error {
		if err := host.Handle("POST /callback/{event}", hook, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if _, ok := access.PrincipalFrom(r.Context()); ok || access.Check(r.Context(), manage) != access.Unauthenticated {
				t.Error("public webhook received signed-in access")
			}
			deliveries++
			w.WriteHeader(204)
		})); err != nil {
			return err
		}
		return host.Handle("POST /callback/manage", manage, http.HandlerFunc(func(http.ResponseWriter, *http.Request) {
			t.Error("private webhook ran without authorization")
		}))
	})
	if err := rt.mountTransports([]transport.Declaration{webhook}); err != nil {
		t.Fatal(err)
	}
	for path, want := range map[string]int{"/callback/received": 204, "/callback/manage": 401, "/callback/%6danage": 401} {
		req := httptest.NewRequest("POST", path, nil)
		w := httptest.NewRecorder()
		rt.ServeHTTP(w, req)
		if w.Code != want {
			t.Errorf("%s: got %d, want %d", path, w.Code, want)
		}
	}
	if deliveries != 1 || authentications != 2 {
		t.Fatalf("got %d deliveries and %d authentication attempts", deliveries, authentications)
	}
}

func TestManagementPathNeverBypassesTheSelectedBusinessRoute(t *testing.T) {
	policy, err := access.NewRequestPolicy(func(context.Context, access.Credentials) (access.Principal, access.RequestCheck, error) {
		return access.Principal{}, nil, access.ErrUnauthenticated
	})
	if err != nil {
		t.Fatal(err)
	}
	rt, err := New(Config{Access: policy})
	if err != nil {
		t.Fatal(err)
	}
	declaration := transport.Custom("events", func(host transport.Host) error {
		return host.Handle("GET books.example.test/{slug}", "operation:books/read", http.HandlerFunc(func(http.ResponseWriter, *http.Request) {
			t.Error("entered business route without credentials")
		}))
	})
	if err := rt.mountTransports([]transport.Declaration{declaration}); err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{"/healthz", "/readyz"} {
		for host, want := range map[string]int{"books.example.test": 401, "internal.example.test": 200} {
			w := httptest.NewRecorder()
			rt.ServeHTTP(w, httptest.NewRequest("GET", "https://"+host+path, nil))
			if w.Code != want {
				t.Errorf("%s%s: got %d want %d", host, path, w.Code, want)
			}
		}
	}
}
