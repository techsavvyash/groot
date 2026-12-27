package access_test

import (
	"context"
	"testing"

	"github.com/techsavvyash/groot/runtimes/go/access"
)

func TestAuthorizationCallbackErrorsRemainUnavailable(t *testing.T) {
	principal := access.Principal{Subject: "reader"}
	authenticate := func(context.Context, access.Credentials) (access.Principal, error) {
		return principal, nil
	}
	original := access.Policy{Authenticate: authenticate, Authorize: func(context.Context, access.Principal, string) (bool, error) {
		return false, access.ErrUnauthenticated
	}}
	bound, err := access.NewRequestPolicy(func(context.Context, access.Credentials) (access.Principal, access.RequestCheck, error) {
		return principal, func(context.Context, string) error { return access.ErrUnauthenticated }, nil
	})
	if err != nil {
		t.Fatal(err)
	}
	for policy, want := range map[*access.Policy]access.Decision{&original: access.Unavailable, bound: access.Unauthenticated} {
		ctx, decision := policy.Verify(t.Context(), access.Credentials{})
		if decision != access.Allow || access.Check(ctx, "operation:books/preview") != want {
			t.Fatalf("unexpected authorization status, wanted %v", want)
		}
	}
}
