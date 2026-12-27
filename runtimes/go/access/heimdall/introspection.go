package heimdallaccess

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"maps"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/techsavvyash/groot/runtimes/go/access"
	"github.com/techsavvyash/groot/runtimes/go/access/internal/weburl"
)

// MCPIntrospection configures a trusted authorization server and the explicit
// mapping from its OAuth scopes to Heimdall workspace permissions.
type MCPIntrospection struct {
	Issuer           string
	Endpoint         string
	ClientID         string
	ClientSecret     string
	AllowedClients   []string
	ScopePermissions map[string][]string
}

// OAuthIdentity contains verified claims for the application account linker.
type OAuthIdentity struct {
	Issuer   string
	Subject  string
	ClientID string
	Scopes   []string
}

// LinkedSession identifies the Heimdall actor and workspace linked by the
// application to the verified OAuth identity.
type LinkedSession struct {
	SessionHandle string
	Issuer        string
	Subject       string
	Workspace     string
}

const (
	introspectionTimeout = 5 * time.Second
	introspectionLimit   = 64 << 10
)

var (
	bearerTokenPattern      = regexp.MustCompile(`^[A-Za-z0-9._~+/-]+=*$`)
	oauthScopePattern       = regexp.MustCompile(`^[\x21\x23-\x5B\x5D-\x7E]+$`)
	oauthCredentialPattern  = regexp.MustCompile(`^[\x20-\x7e]+$`)
	errInvalidIntrospection = errors.New("invalid MCP token introspection configuration")
)

// NewMCPIntrospector constructs a verifier for Options.VerifyMCPToken. It
// introspects each token, then asks link to resolve its verified identity to an
// explicitly linked Heimdall session. The host still checks that session and
// its live permissions before authorizing an operation.
func NewMCPIntrospector(resource access.MCPResource, config MCPIntrospection, link func(context.Context, OAuthIdentity) (LinkedSession, error)) (func(context.Context, string, string) (MCPGrant, error), error) {
	transport := &http.Transport{
		ForceAttemptHTTP2:      true,
		TLSHandshakeTimeout:    introspectionTimeout,
		MaxResponseHeaderBytes: introspectionLimit,
		DisableCompression:     true,
		IdleConnTimeout:        90 * time.Second,
	}
	return newMCPIntrospector(resource, config, link, transport)
}

func newMCPIntrospector(resource access.MCPResource, config MCPIntrospection, link func(context.Context, OAuthIdentity) (LinkedSession, error), transport http.RoundTripper) (func(context.Context, string, string) (MCPGrant, error), error) {
	if link == nil || resource.Validate() != nil || !slices.Contains(resource.AuthorizationServers, config.Issuer) ||
		!weburl.Valid(config.Endpoint, false) || !validOAuthCredential(config.ClientID, 512) ||
		!validOAuthCredential(config.ClientSecret, 4096) || len(config.AllowedClients) == 0 ||
		len(config.ScopePermissions) == 0 {
		return nil, errInvalidIntrospection
	}
	clients := make(map[string]bool, len(config.AllowedClients))
	for _, id := range config.AllowedClients {
		if !validOAuthCredential(id, 512) || strings.TrimSpace(id) != id || clients[id] {
			return nil, errInvalidIntrospection
		}
		clients[id] = true
	}
	permissions := make(map[string][]string, len(config.ScopePermissions))
	for scope, names := range config.ScopePermissions {
		if len(scope) > 128 || !oauthScopePattern.MatchString(scope) || len(names) == 0 ||
			len(resource.ScopesSupported) != 0 && !slices.Contains(resource.ScopesSupported, scope) {
			return nil, errInvalidIntrospection
		}
		seen := make(map[string]bool, len(names))
		for _, permission := range names {
			if len(permission) > 128 || !permissionPattern.MatchString(permission) || seen[permission] {
				return nil, errInvalidIntrospection
			}
			seen[permission] = true
		}
		permissions[scope] = slices.Clone(names)
	}
	client := &http.Client{
		Transport: transport,
		CheckRedirect: func(*http.Request, []*http.Request) error {
			return http.ErrUseLastResponse
		},
	}
	clientID, secret := url.QueryEscape(config.ClientID), url.QueryEscape(config.ClientSecret)
	endpoint, issuer, audience := config.Endpoint, config.Issuer, resource.Resource
	return func(ctx context.Context, token, target string) (MCPGrant, error) {
		if target != audience || len(token) > 16384 || !bearerTokenPattern.MatchString(token) {
			return MCPGrant{}, access.ErrUnauthenticated
		}
		ctx, cancel := context.WithTimeout(ctx, introspectionTimeout)
		defer cancel()
		if ctx.Err() != nil {
			return MCPGrant{}, errUnavailable
		}
		body, err := introspectToken(ctx, client, endpoint, clientID, secret, token)
		if err != nil {
			return MCPGrant{}, err
		}
		identity, expires, ok := introspectedIdentity(body, issuer, audience, clients, time.Now().Unix())
		if !ok {
			return MCPGrant{}, access.ErrUnauthenticated
		}
		granted := make(map[string]bool)
		for _, scope := range identity.Scopes {
			for _, permission := range permissions[scope] {
				granted[permission] = true
			}
		}
		if ctx.Err() != nil {
			return MCPGrant{}, errUnavailable
		}
		session, err := link(ctx, identity)
		if ctx.Err() != nil {
			return MCPGrant{}, errUnavailable
		}
		if err != nil {
			if accessError(err) == access.ErrUnauthenticated {
				return MCPGrant{}, access.ErrUnauthenticated
			}
			return MCPGrant{}, errUnavailable
		}
		if time.Now().Unix() >= expires || !handlePattern.MatchString(session.SessionHandle) || session.SessionHandle == token ||
			!validOAuthIdentifier(session.Issuer) || len(session.Subject) > 1024 || !validOAuthIdentifier(session.Subject) ||
			!workspacePattern.MatchString(session.Workspace) {
			return MCPGrant{}, access.ErrUnauthenticated
		}
		return MCPGrant{
			SessionHandle: session.SessionHandle, Issuer: session.Issuer, Subject: session.Subject,
			Workspace: session.Workspace, Permissions: slices.Sorted(maps.Keys(granted)),
		}, nil
	}, nil
}

func validOAuthCredential(value string, limit int) bool {
	return len(value) <= limit && oauthCredentialPattern.MatchString(value)
}

func validOAuthIdentifier(value string) bool {
	return len(value) <= 2048 && value != "" && strings.TrimSpace(value) == value && utf8.ValidString(value) &&
		strings.IndexFunc(value, unicode.IsControl) < 0
}

func introspectToken(ctx context.Context, client *http.Client, endpoint, clientID, secret, token string) ([]byte, error) {
	form := url.Values{"token": {token}, "token_type_hint": {"access_token"}}
	request, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, strings.NewReader(form.Encode()))
	if err != nil {
		return nil, errUnavailable
	}
	request.SetBasicAuth(clientID, secret)
	request.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	request.Header.Set("Accept", "application/json")
	request.Header.Set("Cache-Control", "no-store")
	response, err := client.Do(request)
	if err != nil {
		return nil, errUnavailable
	}
	defer response.Body.Close()
	if response.StatusCode != http.StatusOK || response.ContentLength > introspectionLimit {
		return nil, errUnavailable
	}
	body, err := io.ReadAll(io.LimitReader(response.Body, introspectionLimit+1))
	if err != nil || len(body) > introspectionLimit || ctx.Err() != nil {
		return nil, errUnavailable
	}
	return body, nil
}

func introspectedIdentity(data []byte, issuer, audience string, clients map[string]bool, now int64) (OAuthIdentity, int64, bool) {
	if !validIntrospectionUnicode(data) {
		return OAuthIdentity{}, 0, false
	}
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.UseNumber()
	value, err := uniqueJSONValue(decoder, 0)
	claims, object := value.(map[string]any)
	if err != nil || !object {
		return OAuthIdentity{}, 0, false
	}
	if _, err := decoder.Token(); err != io.EOF {
		return OAuthIdentity{}, 0, false
	}
	active, _ := claims["active"].(bool)
	issuedBy, _ := claims["iss"].(string)
	subject, _ := claims["sub"].(string)
	client, _ := claims["client_id"].(string)
	tokenType, _ := claims["token_type"].(string)
	_, confirmation := claims["cnf"]
	expires, validTimes := introspectionExpiration(claims, now)
	if !active || issuedBy != issuer || len(subject) > 1024 || !validOAuthIdentifier(subject) || !clients[client] ||
		!strings.EqualFold(tokenType, "Bearer") || !validIntrospectionAudience(claims["aud"], audience) ||
		confirmation || !validTimes {
		return OAuthIdentity{}, 0, false
	}
	if use, ok := claims["token_use"]; ok && use != "access" {
		return OAuthIdentity{}, 0, false
	}
	scopes, ok := introspectionScopes(claims)
	if !ok {
		return OAuthIdentity{}, 0, false
	}
	return OAuthIdentity{Issuer: issuer, Subject: subject, ClientID: client, Scopes: scopes}, expires, true
}

func introspectionExpiration(claims map[string]any, now int64) (int64, bool) {
	expires, ok := claims["exp"].(json.Number)
	if !ok {
		return 0, false
	}
	expiration, err := expires.Int64()
	if err != nil || expiration <= now || expiration > 1<<53-1 {
		return 0, false
	}
	for _, name := range []string{"iat", "nbf"} {
		if raw, present := claims[name]; present {
			number, ok := raw.(json.Number)
			if !ok {
				return 0, false
			}
			date, err := number.Int64()
			if err != nil || date > now || date < -(1<<53-1) {
				return 0, false
			}
		}
	}
	return expiration, true
}

func validIntrospectionAudience(value any, audience string) bool {
	if single, ok := value.(string); ok {
		return single == audience
	}
	list, ok := value.([]any)
	if !ok {
		return false
	}
	matched := false
	for _, item := range list {
		id, ok := item.(string)
		if !ok || !validOAuthIdentifier(id) {
			return false
		}
		matched = matched || id == audience
	}
	return matched
}

func introspectionScopes(claims map[string]any) ([]string, bool) {
	raw, present := claims["scope"]
	if !present {
		return nil, true
	}
	scope, ok := raw.(string)
	if !ok {
		return nil, false
	}
	var scopes []string
	seen := make(map[string]bool)
	for _, name := range strings.Split(scope, " ") {
		if len(name) > 128 || !oauthScopePattern.MatchString(name) {
			return nil, false
		}
		if !seen[name] {
			scopes = append(scopes, name)
			seen[name] = true
		}
	}
	return scopes, true
}

// encoding/json replaces unpaired surrogate escapes with U+FFFD. Reject
// those escapes so two different OAuth subjects cannot decode identically.
func validIntrospectionUnicode(data []byte) bool {
	if !utf8.Valid(data) {
		return false
	}
	codeUnit := func(data []byte) (uint64, bool) {
		if len(data) < 4 {
			return 0, false
		}
		unit, err := strconv.ParseUint(string(data[:4]), 16, 16)
		return unit, err == nil
	}
	for i := 0; i < len(data); i++ {
		if data[i] != '\\' {
			continue
		}
		i++
		if i == len(data) {
			return false
		}
		if data[i] != 'u' {
			continue
		}
		unit, ok := codeUnit(data[i+1:])
		if !ok || unit >= 0xdc00 && unit <= 0xdfff {
			return false
		}
		i += 4
		if unit >= 0xd800 && unit <= 0xdbff {
			if !bytes.HasPrefix(data[i+1:], []byte(`\u`)) {
				return false
			}
			low, ok := codeUnit(data[i+3:])
			if !ok || low < 0xdc00 || low > 0xdfff {
				return false
			}
			i += 6
		}
	}
	return true
}

// Standard JSON unmarshaling accepts duplicate fields. Disallow them even
// in extension objects, where a downstream consumer could otherwise see
// different claims. Bound the depth as well as the response size.
func uniqueJSONValue(decoder *json.Decoder, depth int) (any, error) {
	if depth > 64 {
		return nil, access.ErrUnauthenticated
	}
	token, err := decoder.Token()
	if err != nil {
		return nil, err
	}
	switch token {
	case json.Delim('{'):
		object := make(map[string]any)
		for decoder.More() {
			key, err := decoder.Token()
			name, ok := key.(string)
			if err != nil || !ok {
				return nil, access.ErrUnauthenticated
			}
			if _, duplicate := object[name]; duplicate {
				return nil, access.ErrUnauthenticated
			}
			value, err := uniqueJSONValue(decoder, depth+1)
			if err != nil {
				return nil, err
			}
			object[name] = value
		}
		_, err := decoder.Token()
		return object, err
	case json.Delim('['):
		var list []any
		for decoder.More() {
			value, err := uniqueJSONValue(decoder, depth+1)
			if err != nil {
				return nil, err
			}
			list = append(list, value)
		}
		_, err := decoder.Token()
		return list, err
	default:
		return token, nil
	}
}
