// Package access carries verified request identities and authorizes use cases.
package access

import (
	"context"
	"errors"
	"net/netip"
	"sync"
)

// Principal is the identity verified by the application's authenticator.
type Principal struct {
	Subject   string
	Workspace string
}

// Credentials are transport metadata only. RequestedWorkspace remains a hint
// until the authenticator verifies access to it.
type Credentials struct {
	Bearer             string
	RequestedWorkspace string
	Transport          string
	Peer               netip.Addr
	Proxied            bool
}

// Policy combines trusted identity verification with stable operation access.
type Policy struct {
	Authenticate func(context.Context, Credentials) (Principal, error)
	Authorize    func(context.Context, Principal, string) (bool, error)
}

var ErrUnauthenticated = errors.New("unauthenticated")

type Decision uint8

const (
	Allow Decision = iota
	Unauthenticated
	Forbidden
	Unavailable
)

func (d Decision) Public() (status int, code, message string) {
	switch d {
	case Allow:
		return 200, "", ""
	case Unauthenticated:
		return 401, "groot.unauthenticated", "Authentication required"
	case Forbidden:
		return 403, "groot.forbidden", "Access denied"
	default:
		return 503, "groot.access_unavailable", "Access verification unavailable"
	}
}

func (p Policy) Validate() error {
	if p.Authenticate == nil || p.Authorize == nil {
		return errors.New("access policy requires an authenticator and authorizer")
	}
	return nil
}

type requestKey struct{}
type request struct {
	actor  Principal
	policy Policy
	checks sync.Map
}

// Verify binds a principal to one operation context. Authentication failures
// never disclose credentials or dependency errors.
func (p Policy) Verify(ctx context.Context, credentials Credentials) (verified context.Context, decision Decision) {
	defer func() {
		if recover() != nil {
			verified, decision = ctx, Unavailable
		}
	}()
	actor, err := p.Authenticate(ctx, credentials)
	if errors.Is(err, ErrUnauthenticated) || (err == nil && actor.Subject == "") {
		return ctx, Unauthenticated
	}
	if err != nil {
		return ctx, Unavailable
	}
	return context.WithValue(ctx, requestKey{}, &request{actor: actor, policy: p}), Allow
}

func PrincipalFrom(ctx context.Context) (Principal, bool) {
	state, ok := ctx.Value(requestKey{}).(*request)
	if !ok {
		return Principal{}, false
	}
	return state.actor, true
}

// Check evaluates one stable operation permission for the verified principal.
// Direct callers without a transport policy retain ordinary Go call semantics.
func Check(ctx context.Context, operation string) Decision {
	state, protected := ctx.Value(requestKey{}).(*request)
	if !protected {
		return Allow
	}
	value, _ := state.checks.LoadOrStore(operation, sync.OnceValue(func() (decision Decision) {
		defer func() {
			if recover() != nil {
				decision = Unavailable
			}
		}()
		allowed, err := state.policy.Authorize(ctx, state.actor, operation)
		if err != nil {
			return Unavailable
		}
		if !allowed {
			return Forbidden
		}
		return Allow
	}))
	return value.(func() Decision)()
}
