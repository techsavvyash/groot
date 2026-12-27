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

	authenticateRequest ScopedAuthenticator
	public              map[string]bool
	cookie              *SessionCookie
	resource            *MCPResource
}

// RequestCheck authorizes an operation using the identity evidence retained by
// this request's authenticator. Returning nil permits the operation.
type RequestCheck func(context.Context, string) error

// RequestAuthenticator returns the public principal and its private check.
type RequestAuthenticator func(context.Context, Credentials) (Principal, RequestCheck, error)

// ScopedAuthenticator may attach SDK evidence to the incoming context. The
// host publishes it only after successful authentication of this request.
type ScopedAuthenticator func(context.Context, Credentials) (context.Context, Principal, RequestCheck, error)

// NewRequestPolicy binds private authorization evidence to one request at a
// time without putting it in the public Principal.
func NewRequestPolicy(authenticate RequestAuthenticator) (*Policy, error) {
	if authenticate == nil {
		return nil, errors.New("access policy requires a request authenticator")
	}
	return NewScopedPolicy(func(ctx context.Context, credentials Credentials) (context.Context, Principal, RequestCheck, error) {
		actor, check, err := authenticate(ctx, credentials)
		return ctx, actor, check, err
	}, Options{})
}

var (
	ErrUnauthenticated   = errors.New("unauthenticated")
	ErrForbidden         = errors.New("forbidden")
	ErrInsufficientScope = errors.New("insufficient OAuth scope")
	errAuthorizer        = errors.New("access authorizer unavailable")
)

type Decision uint8

const (
	Allow Decision = iota
	Unauthenticated
	Forbidden
	Unavailable
	InsufficientScope
)

func (d Decision) Public() (status int, code, message string) {
	switch d {
	case Allow:
		return 200, "", ""
	case Unauthenticated:
		return 401, "groot.unauthenticated", "Authentication required"
	case Forbidden, InsufficientScope:
		return 403, "groot.forbidden", "Access denied"
	default:
		return 503, "groot.access_unavailable", "Access verification unavailable"
	}
}

func (p Policy) Validate() error {
	if p.authenticateRequest != nil {
		if p.Authenticate != nil || p.Authorize != nil {
			return errors.New("access policy cannot combine request authentication with separate callbacks")
		}
		return nil
	}
	if p.Authenticate == nil || p.Authorize == nil {
		return errors.New("access policy requires an authenticator and authorizer")
	}
	return nil
}

type requestKey struct{}
type request struct {
	actor  Principal
	check  RequestCheck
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
	var actor Principal
	var check RequestCheck
	var err error
	bound := ctx
	if p.authenticateRequest != nil {
		bound, actor, check, err = p.authenticateRequest(ctx, credentials)
	} else {
		actor, err = p.Authenticate(ctx, credentials)
		check = func(ctx context.Context, operation string) error {
			allowed, err := p.Authorize(ctx, actor, operation)
			// The original callback contract uses false for a denial and
			// every non-nil authorization error for an unavailable verifier.
			if err != nil {
				return errAuthorizer
			}
			if !allowed {
				return ErrForbidden
			}
			return nil
		}
	}
	if err != nil {
		return ctx, decisionForError(err)
	}
	if actor.Subject == "" {
		return ctx, Unauthenticated
	}
	if check == nil || bound == nil {
		return ctx, Unavailable
	}
	return context.WithValue(bound, requestKey{}, &request{actor: actor, check: check}), Allow
}

func decisionForError(err error) Decision {
	switch {
	case err == nil:
		return Allow
	case errors.Is(err, ErrUnauthenticated):
		return Unauthenticated
	case errors.Is(err, ErrInsufficientScope):
		return InsufficientScope
	case errors.Is(err, ErrForbidden):
		return Forbidden
	default:
		return Unavailable
	}
}

func PrincipalFrom(ctx context.Context) (Principal, bool) {
	state, ok := ctx.Value(requestKey{}).(*request)
	if !ok || state.actor.Subject == "" {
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
		return decisionForError(state.check(ctx, operation))
	}))
	return value.(func() Decision)()
}
