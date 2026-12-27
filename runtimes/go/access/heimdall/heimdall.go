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

// Options binds the policy to a trusted client and workspace. Permissions maps
// canonical Groot operation IDs to Heimdall workspace permissions.
type Options struct {
	ClientID string
	// MCPClientID overrides ClientID for MCP over HTTP and stdio.
	MCPClientID string
	Workspace   string
	Permissions map[string]string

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
	case !workspacePattern.MatchString(options.Workspace):
		return nil, errors.New("invalid Heimdall access workspace")
	}
	options.Permissions = maps.Clone(options.Permissions)
	for operation, permission := range options.Permissions {
		if len(operation) > 160 || !operationPattern.MatchString(operation) || len(permission) > 128 || !permissionPattern.MatchString(permission) {
			return nil, errors.New("invalid Heimdall access operation or permission mapping")
		}
	}

	return access.NewRequestPolicy(func(ctx context.Context, credentials access.Credentials) (access.Principal, access.RequestCheck, error) {
		clientID := options.ClientID
		if options.MCPClientID != "" && (credentials.Transport == "mcp" || credentials.Transport == "mcp-stdio") {
			clientID = options.MCPClientID
		}
		handle := credentials.Bearer
		if credentials.Transport == "mcp-stdio" {
			if options.StdioSession == nil || handle != "" {
				return access.Principal{}, nil, access.ErrUnauthenticated
			}
			var err error
			handle, err = options.StdioSession(ctx)
			if err != nil {
				return access.Principal{}, nil, accessError(err)
			}
		}
		// OIDC access tokens are not session handles. The bound SDK API
		// still validates the exact handle format, binding, and live session.
		if !handlePattern.MatchString(handle) {
			return access.Principal{}, nil, access.ErrUnauthenticated
		}
		if credentials.RequestedWorkspace != "" && credentials.RequestedWorkspace != options.Workspace {
			return access.Principal{}, nil, access.ErrForbidden
		}
		if ctx.Err() != nil {
			return access.Principal{}, nil, errUnavailable
		}
		principal, err := backend.Authenticate(ctx, heimdall.SessionCredential{ClientID: clientID, Handle: handle})
		if err != nil {
			return access.Principal{}, nil, accessError(err)
		}
		if ctx.Err() != nil {
			return access.Principal{}, nil, errUnavailable
		}
		if principal == nil {
			return access.Principal{}, nil, access.ErrUnauthenticated
		}
		identity := principal.Identity()
		if identity.Issuer == "" || identity.Subject == "" {
			return access.Principal{}, nil, access.ErrUnauthenticated
		}
		if principal.ClientID() != clientID {
			return access.Principal{}, nil, access.ErrForbidden
		}
		check := func(ctx context.Context, operation string) error {
			permission, ok := options.Permissions[operation]
			if !ok {
				return access.ErrForbidden
			}
			if ctx.Err() != nil {
				return errUnavailable
			}
			if err := backend.Require(ctx, options.Workspace, principal, permission); err != nil {
				return accessError(err)
			}
			if ctx.Err() != nil {
				return errUnavailable
			}
			return nil
		}
		return access.Principal{Subject: identity.Subject, Workspace: options.Workspace}, check, nil
	})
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
