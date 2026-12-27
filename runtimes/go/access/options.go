package access

import (
	"context"
	"errors"
	"net/http"
	"regexp"
	"slices"
	"strings"

	"github.com/techsavvyash/groot/runtimes/go/access/internal/weburl"
)

// Options configures transport checks independently of identity verification.
type Options struct {
	PublicOperations []string
	SessionCookie    *SessionCookie
	MCPResource      *MCPResource
}

// SessionCookie accepts one named HTTP-only session handle on HTTP routes.
// Origins are trusted browser origins, without paths or a trailing slash.
type SessionCookie struct {
	Name    string   `json:"name"`
	Origins []string `json:"origins"`
}

// Set returns a host-only session cookie. Sign-in and refresh handlers own
// issuance and persistence. Pass an empty handle to expire the cookie.
func (c SessionCookie) Set(handle string) *http.Cookie {
	cookie := &http.Cookie{Name: c.Name, Value: handle, Path: "/", HttpOnly: true, Secure: true, SameSite: http.SameSiteLaxMode}
	if handle == "" {
		cookie.MaxAge = -1
	}
	return cookie
}

type browserKey struct{}
type browserSession struct {
	name, handle string
	write        bool
}

// BrowserRequest scopes the configured cookie to this HTTP request. A
// credential on a public refresh route is still unverified.
func (p *Policy) BrowserRequest(ctx context.Context, r *http.Request) (context.Context, Decision) {
	if p == nil || p.cookie == nil {
		return ctx, Allow
	}
	handle, decision := p.CookieCredential(r)
	if decision != Allow {
		return ctx, decision
	}
	state := browserSession{p.cookie.Name, handle, r.Header.Get("Origin") != "" && p.cookie.AcceptsOrigin(r)}
	return context.WithValue(ctx, browserKey{}, state), Allow
}

// SessionCookieHandle returns the presented handle for refresh and logout.
// Use PrincipalFrom for identity. Never trust this value as an actor.
func SessionCookieHandle(ctx context.Context) (string, bool) {
	state, ok := ctx.Value(browserKey{}).(browserSession)
	return state.handle, ok && state.handle != ""
}

var sessionHandle = regexp.MustCompile(`^[A-Za-z0-9_-]{1,128}$`)

// NewSessionCookie builds a Set-Cookie header only on a trusted browser
// request. Supply an empty handle to expire the cookie.
func NewSessionCookie(ctx context.Context, handle string) (*http.Cookie, error) {
	state, ok := ctx.Value(browserKey{}).(browserSession)
	if !ok || !state.write || handle != "" && !sessionHandle.MatchString(handle) {
		return nil, ErrForbidden
	}
	return SessionCookie{Name: state.name}.Set(handle), nil
}

const ResourceMetadataPath = "/.well-known/oauth-protected-resource/mcp"

// MCPResource is the public RFC 9728 description of the hosted /mcp resource.
// Its identifier is configured by the application, never derived from Host.
type MCPResource struct {
	Resource             string   `json:"resource"`
	AuthorizationServers []string `json:"authorizationServers"`
	ScopesSupported      []string `json:"scopesSupported,omitempty"`
}

func (r MCPResource) Origin() string      { return strings.TrimSuffix(r.Resource, "/mcp") }
func (r MCPResource) MetadataURL() string { return r.Origin() + ResourceMetadataPath }

var (
	publicOperation = regexp.MustCompile(`^operation:[A-Za-z0-9_-]+(/[A-Za-z0-9_.-]+)+$`)
	cookieName      = regexp.MustCompile(`^[a-zA-Z0-9_-]{1,128}$`)
	scopeName       = regexp.MustCompile(`^[\x21\x23-\x5B\x5D-\x7E]{1,128}$`)
)

func (c SessionCookie) Validate() error {
	invalid := errors.New("invalid session cookie name or trusted origins")
	if !cookieName.MatchString(c.Name) || len(c.Origins) == 0 {
		return invalid
	}
	for _, origin := range c.Origins {
		if !weburl.Valid(origin, true) {
			return invalid
		}
	}
	return nil
}

func (r MCPResource) Validate() error {
	invalid := errors.New("invalid MCP protected resource metadata")
	if len(r.Resource) > 2048 || !strings.HasSuffix(r.Resource, "/mcp") || !weburl.Valid(r.Origin(), true) || len(r.AuthorizationServers) == 0 {
		return invalid
	}
	for _, issuer := range r.AuthorizationServers {
		if !weburl.Valid(issuer, false) {
			return invalid
		}
	}
	for _, scope := range r.ScopesSupported {
		if !scopeName.MatchString(scope) {
			return invalid
		}
	}
	return nil
}

// NewScopedPolicy snapshots transport settings and binds successful requests
// to the SDK context returned by authenticate.
func NewScopedPolicy(authenticate ScopedAuthenticator, opts Options) (*Policy, error) {
	if authenticate == nil {
		return nil, errors.New("access policy requires a request authenticator")
	}
	p := &Policy{authenticateRequest: authenticate, public: map[string]bool{}}
	for _, operation := range opts.PublicOperations {
		if !publicOperation.MatchString(operation) || len(operation) > 160 || p.public[operation] {
			return nil, errors.New("invalid public operation")
		}
		p.public[operation] = true
	}
	if c := opts.SessionCookie; c != nil {
		if err := c.Validate(); err != nil {
			return nil, err
		}
		p.cookie = &SessionCookie{Name: c.Name, Origins: slices.Clone(c.Origins)}
	}
	if r := opts.MCPResource; r != nil {
		if err := r.Validate(); err != nil {
			return nil, err
		}
		p.resource = &MCPResource{Resource: r.Resource, AuthorizationServers: slices.Clone(r.AuthorizationServers), ScopesSupported: slices.Clone(r.ScopesSupported)}
	}
	return p, nil
}

func (p *Policy) CookieName() string {
	if p == nil || p.cookie == nil {
		return ""
	}
	return p.cookie.Name
}

func (p *Policy) MCPResource() *MCPResource {
	if p == nil || p.resource == nil {
		return nil
	}
	return &MCPResource{Resource: p.resource.Resource, AuthorizationServers: slices.Clone(p.resource.AuthorizationServers), ScopesSupported: slices.Clone(p.resource.ScopesSupported)}
}

func (p *Policy) HasPublicOperations() bool { return p != nil && len(p.public) > 0 }

// Public requires every operation in a composition to be explicitly public.
func (p *Policy) Public(operations ...string) bool {
	if p == nil || len(operations) == 0 {
		return false
	}
	for _, operation := range operations {
		if !p.public[operation] {
			return false
		}
	}
	return true
}

// Anonymous installs a real, deny-by-default request boundary. Do not use an
// ordinary context here: unhosted calls intentionally skip access.Check.
func (p *Policy) Anonymous(ctx context.Context) context.Context {
	return context.WithValue(ctx, requestKey{}, &request{check: func(_ context.Context, operation string) error {
		if p.Public(operation) {
			return nil
		}
		return ErrUnauthenticated
	}})
}

func IsAnonymous(ctx context.Context) bool {
	state, ok := ctx.Value(requestKey{}).(*request)
	return ok && state.actor.Subject == ""
}

// CookieCredential returns a single unambiguous session cookie. Authorization
// headers and cookies cannot select different identities on the same request.
func (p *Policy) CookieCredential(r *http.Request) (string, Decision) {
	if p == nil || p.cookie == nil {
		return "", Allow
	}
	var handle string
	for _, header := range r.Header.Values("Cookie") {
		for _, pair := range strings.Split(header, ";") {
			key, value, ok := strings.Cut(strings.TrimSpace(pair), "=")
			if strings.TrimSpace(key) != p.cookie.Name {
				continue
			}
			if !ok || handle != "" || value == "" || key != p.cookie.Name || len(r.Header.Values("Authorization")) > 0 {
				return "", Unauthenticated
			}
			if !sessionHandle.MatchString(value) {
				return "", Unauthenticated
			}
			handle = value
		}
	}
	if handle != "" && !p.cookie.AcceptsOrigin(r) {
		return "", Forbidden
	}
	return handle, Allow
}

// AcceptsOrigin checks browser credentials against deployment configuration.
// A missing Origin is accepted only for read-only HTTP methods.
func (c SessionCookie) AcceptsOrigin(r *http.Request) bool {
	origins := r.Header.Values("Origin")
	if len(origins) > 1 || strings.EqualFold(r.Header.Get("Sec-Fetch-Site"), "cross-site") {
		return false
	}
	if len(origins) == 0 {
		return r.Method == "GET" || r.Method == "HEAD" || r.Method == "OPTIONS"
	}
	return slices.Contains(c.Origins, origins[0])
}
