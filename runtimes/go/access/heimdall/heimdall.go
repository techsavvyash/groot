// Package heimdallaccess uses Heimdall sessions and workspace permissions
// to protect Groot transport operations.
package heimdallaccess

import (
	"context"
	"errors"
	"maps"
	"regexp"

	"github.com/techsavvyash/groot/runtimes/go/access"
	heimdall "github.com/techsavvyash/heimdall/sdk/go"
)

// Public is an explicit exemption in a permission map. It cannot collide
// with a legal Heimdall permission name.
const Public = "@public"

type principalKey struct{}

// PrincipalFrom returns the exact, client-bound actor used for authorization.
// Use it in inbound adapters with the issuing SDK client. Public requests have no actor.
func PrincipalFrom(ctx context.Context) (*heimdall.Principal, bool) {
	if _, ok := access.PrincipalFrom(ctx); !ok {
		return nil, false
	}
	actor, ok := ctx.Value(principalKey{}).(*heimdall.Principal)
	return actor, ok && actor != nil
}

// MCPGrant is the result of verifying an external access token and resolving
// an explicit link to a Heimdall session. Issuer and Subject identify the
// linked Heimdall account. Permissions are the subset allowed by the external
// grant in Workspace. Every protected operation also requires live SDK approval.
type MCPGrant struct {
	SessionHandle string
	Issuer        string
	Subject       string
	Workspace     string
	Permissions   []string
}

// Options binds the policy to a trusted client and workspace. Permissions maps
// canonical Groot operation IDs to Heimdall workspace permissions.
type Options struct {
	ClientID string
	// MCPClientID overrides ClientID for MCP over HTTP and stdio.
	MCPClientID string
	Workspace   string
	Permissions map[string]string

	// WorkspaceFromRequest accepts X-Groot-Workspace as a selector. Without
	// a header, Workspace remains the default. Require verifies membership.
	WorkspaceFromRequest bool
	SessionCookie        *access.SessionCookie
	MCPResource          *access.MCPResource
	// VerifyMCPToken validates an OAuth bearer for the configured resource and
	// resolves its active grant on every request. Required with MCPResource.
	// Invalid tokens must return access.ErrUnauthenticated.
	VerifyMCPToken func(ctx context.Context, token, resource string) (MCPGrant, error)

	// StdioSession may supply a trusted session handle for each MCP stdio
	// request. Stdio access requires this callback.
	StdioSession func(context.Context) (string, error)
}

// Backend provides the bound session and workspace authorization functions.
// It also lets callers use the SDK's in-memory fixtures in tests.
type Backend struct {
	Authenticate func(context.Context, heimdall.SessionCredential) (*heimdall.Principal, error)
	Require      func(context.Context, string, *heimdall.Principal, string) error
}

var (
	clientPattern     = regexp.MustCompile(`^[A-Za-z0-9_-]+(@[A-Za-z0-9_-]+)?$`)
	workspacePattern  = regexp.MustCompile(`^[A-Za-z0-9_-]{1,128}$`)
	operationPattern  = regexp.MustCompile(`^operation:[A-Za-z0-9_-]+(/[A-Za-z0-9_.-]+)+$`)
	permissionPattern = regexp.MustCompile(`^[a-z][a-z0-9_]*(\.[a-z][a-z0-9_]*)*$`)
	handlePattern     = regexp.MustCompile(`^[A-Za-z0-9_-]{1,128}$`)
	errUnavailable    = errors.New("Heimdall access unavailable")
)

// Must is intended for static application declarations. Invalid setup stops
// startup without exposing connection settings or falling back to open access.
func Must(policy *access.Policy, err error) *access.Policy {
	if err != nil || policy == nil || policy.Validate() != nil {
		panic("invalid Heimdall access policy")
	}
	return policy
}

// New builds a policy with the official SDK. Authentication uses the bound
// session API without requesting idle renewal.
func New(client *heimdall.Client, options Options) (*access.Policy, error) {
	if client == nil {
		return nil, errors.New("Heimdall access requires an SDK client")
	}
	return NewWithBackend(Backend{
		Authenticate: func(ctx context.Context, credential heimdall.SessionCredential) (*heimdall.Principal, error) {
			return client.Authenticate(ctx, credential)
		},
		Require: func(ctx context.Context, workspace string, principal *heimdall.Principal, permission string) error {
			return client.Tenant(workspace).Require(ctx, principal, permission)
		},
	}, options)
}

// NewWithBackend builds a policy using explicitly provided Heimdall callbacks.
func NewWithBackend(backend Backend, options Options) (*access.Policy, error) {
	switch {
	case backend.Authenticate == nil || backend.Require == nil:
		return nil, errors.New("Heimdall access requires authentication and workspace authorization")
	case !validClientID(options.ClientID):
		return nil, errors.New("invalid Heimdall access client ID")
	case options.MCPClientID != "" && !validClientID(options.MCPClientID):
		return nil, errors.New("invalid Heimdall access MCP client ID")
	case (options.MCPResource == nil) != (options.VerifyMCPToken == nil):
		return nil, errors.New("MCP resource and token verifier must be configured together")
	case !(options.WorkspaceFromRequest && options.Workspace == "") && !workspacePattern.MatchString(options.Workspace):
		return nil, errors.New("invalid Heimdall access workspace")
	}
	settings := access.Options{SessionCookie: options.SessionCookie, MCPResource: options.MCPResource}
	var audience string
	if options.MCPResource != nil {
		audience = options.MCPResource.Resource
	}
	options.Permissions = maps.Clone(options.Permissions)
	for operation, permission := range options.Permissions {
		if len(operation) > 160 || !operationPattern.MatchString(operation) || len(permission) > 128 || (permission != Public && !permissionPattern.MatchString(permission)) {
			return nil, errors.New("invalid Heimdall access operation or permission mapping")
		}
		if permission == Public {
			settings.PublicOperations = append(settings.PublicOperations, operation)
		}
	}

	return access.NewScopedPolicy(func(ctx context.Context, credentials access.Credentials) (context.Context, access.Principal, access.RequestCheck, error) {
		clientID := options.ClientID
		if options.MCPClientID != "" && (credentials.Transport == "mcp" || credentials.Transport == "mcp-stdio") {
			clientID = options.MCPClientID
		}
		handle := credentials.Bearer
		if credentials.Transport == "mcp-stdio" {
			if options.StdioSession == nil || handle != "" {
				return ctx, access.Principal{}, nil, access.ErrUnauthenticated
			}
			var err error
			handle, err = options.StdioSession(ctx)
			if err != nil {
				return ctx, access.Principal{}, nil, accessError(err)
			}
		}
		var grant MCPGrant
		var granted map[string]bool
		if credentials.Transport == "mcp" && options.VerifyMCPToken != nil {
			if handle == "" || len(handle) > 16384 {
				return ctx, access.Principal{}, nil, access.ErrUnauthenticated
			}
			var err error
			grant, err = options.VerifyMCPToken(ctx, handle, audience)
			if err != nil {
				return ctx, access.Principal{}, nil, accessError(err)
			}
			if grant.SessionHandle == handle || grant.Issuer == "" || grant.Subject == "" || !workspacePattern.MatchString(grant.Workspace) {
				return ctx, access.Principal{}, nil, access.ErrUnauthenticated
			}
			granted = make(map[string]bool, len(grant.Permissions))
			for _, permission := range grant.Permissions {
				if len(permission) > 128 || !permissionPattern.MatchString(permission) {
					return ctx, access.Principal{}, nil, access.ErrUnauthenticated
				}
				granted[permission] = true
			}
			handle = grant.SessionHandle
		}
		// OIDC access tokens are not session handles. The bound SDK API
		// still validates the exact handle format, binding, and live session.
		if !handlePattern.MatchString(handle) {
			return ctx, access.Principal{}, nil, access.ErrUnauthenticated
		}
		workspace := options.Workspace
		if workspace == "" && options.WorkspaceFromRequest && granted != nil {
			workspace = grant.Workspace
		}
		if credentials.RequestedWorkspace != "" {
			if !options.WorkspaceFromRequest && credentials.RequestedWorkspace != workspace {
				return ctx, access.Principal{}, nil, access.ErrForbidden
			}
			workspace = credentials.RequestedWorkspace
		}
		if !workspacePattern.MatchString(workspace) || granted != nil && grant.Workspace != workspace {
			return ctx, access.Principal{}, nil, access.ErrForbidden
		}
		if ctx.Err() != nil {
			return ctx, access.Principal{}, nil, errUnavailable
		}
		principal, err := backend.Authenticate(ctx, heimdall.SessionCredential{ClientID: clientID, Handle: handle})
		if err != nil {
			return ctx, access.Principal{}, nil, accessError(err)
		}
		if ctx.Err() != nil {
			return ctx, access.Principal{}, nil, errUnavailable
		}
		if principal == nil {
			return ctx, access.Principal{}, nil, access.ErrUnauthenticated
		}
		identity := principal.Identity()
		if identity.Issuer == "" || identity.Subject == "" || granted != nil && (grant.Issuer != identity.Issuer || grant.Subject != identity.Subject) {
			return ctx, access.Principal{}, nil, access.ErrUnauthenticated
		}
		if principal.ClientID() != clientID {
			return ctx, access.Principal{}, nil, access.ErrForbidden
		}
		check := func(ctx context.Context, operation string) error {
			permission, ok := options.Permissions[operation]
			if !ok {
				return access.ErrForbidden
			}
			if ctx.Err() != nil {
				return errUnavailable
			}
			if permission == Public {
				return nil
			}
			if granted != nil && !granted[permission] {
				return access.ErrInsufficientScope
			}
			if err := backend.Require(ctx, workspace, principal, permission); err != nil {
				return accessError(err)
			}
			if ctx.Err() != nil {
				return errUnavailable
			}
			return nil
		}
		return context.WithValue(ctx, principalKey{}, principal), access.Principal{Subject: identity.Subject, Workspace: workspace}, check, nil
	}, settings)
}

func validClientID(id string) bool {
	return len(id) <= 128 && clientPattern.MatchString(id)
}

func accessError(err error) error {
	switch {
	case errors.Is(err, heimdall.ErrUnauthenticated), errors.Is(err, access.ErrUnauthenticated):
		return access.ErrUnauthenticated
	case errors.Is(err, heimdall.ErrForbidden), errors.Is(err, access.ErrForbidden):
		return access.ErrForbidden
	default:
		return errUnavailable
	}
}
