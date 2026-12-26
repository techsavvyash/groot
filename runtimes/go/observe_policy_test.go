package groot

import (
	"context"
	"slices"
	"testing"

	"github.com/techsavvyash/groot/runtimes/go/access"
)

func TestRequiredOperationsAuthorizeEachCanonicalIDOnce(t *testing.T) {
	const preview = "operation:shipping/preview"
	const quote = "operation:shipping/quote"
	var calls []string
	policy := access.Policy{
		Authenticate: func(context.Context, access.Credentials) (access.Principal, error) {
			return access.Principal{Subject: "actor", Workspace: "workspace"}, nil
		},
		Authorize: func(_ context.Context, _ access.Principal, operation string) (bool, error) {
			calls = append(calls, operation)
			return true, nil
		},
	}
	ctx, decision := policy.Verify(t.Context(), access.Credentials{Bearer: "token"})
	if decision != access.Allow {
		t.Fatalf("authentication = %v", decision)
	}
	if decision := authorizeOperations(ctx, preview, []string{quote, preview, quote}); decision != access.Allow ||
		!slices.Equal(calls, []string{preview, quote}) {
		t.Fatalf("authorization = %v; calls = %v", decision, calls)
	}
}
