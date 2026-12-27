package groot

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"strings"
	"time"

	"github.com/techsavvyash/groot/runtimes/go/access"
)

// Limits bound admitted requests. Zero fields receive local-safe defaults.
type Limits struct {
	BodyBytes      int64
	Concurrent     int
	RequestTimeout time.Duration
	ReadyTimeout   time.Duration
	DrainTimeout   time.Duration
	// HTTPRoutes overrides request limits on exact registered HTTP method
	// and path patterns. Zero override fields inherit the host default.
	HTTPRoutes map[string]RequestLimits
}

func (limits Limits) defaults() (Limits, error) {
	if !(RequestLimits{BodyBytes: limits.BodyBytes, RequestTimeout: limits.RequestTimeout}).valid() ||
		limits.Concurrent < 0 || limits.ReadyTimeout < 0 || limits.DrainTimeout < 0 {
		return Limits{}, errors.New("runtime limits must be positive")
	}
	if limits.BodyBytes == 0 {
		limits.BodyBytes = 1 << 20
	}
	if limits.Concurrent == 0 {
		limits.Concurrent = 128
	}
	if limits.RequestTimeout == 0 {
		limits.RequestTimeout = 30 * time.Second
	}
	if limits.ReadyTimeout == 0 {
		limits.ReadyTimeout = time.Second
	}
	if limits.DrainTimeout == 0 {
		limits.DrainTimeout = 10 * time.Second
	}
	routes, err := snapshotRouteLimits(limits.HTTPRoutes)
	if err != nil {
		return Limits{}, err
	}
	limits.HTTPRoutes = routes
	return limits, nil
}

// ReadyCheck checks one dependency required by the active runtime graph.
type ReadyCheck func(context.Context) error

func (rt *Runtime) ready(w http.ResponseWriter, r *http.Request, probe, origins string) {
	if rt.draining.Load() {
		writePublic(w, 503, "groot.not_ready", "Not ready")
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), rt.limits.ReadyTimeout)
	defer cancel()
	for _, check := range rt.readiness {
		if check == nil || check(ctx) != nil || ctx.Err() != nil {
			writePublic(w, 503, "groot.not_ready", "Not ready")
			return
		}
	}
	if origins != "" && r.Method == http.MethodGet && r.Header.Get("X-Groot-Dev-Probe") == probe && len(r.Header.Values("X-Groot-Dev-Probe")) == 1 {
		w.Header().Set("X-Groot-Dev-Origins", origins)
	}
	w.Header().Set("Content-Type", "application/json")
	_, _ = w.Write([]byte(`{"status":"ready"}`))
}

func writeAccessFailure(w http.ResponseWriter, decision access.Decision, resource *access.MCPResource) {
	if decision == access.Unauthenticated || decision == access.InsufficientScope && resource != nil {
		challenge := "Bearer"
		if decision == access.InsufficientScope {
			challenge += " error=\"insufficient_scope\","
		}
		if resource != nil {
			challenge += " resource_metadata=\"" + resource.MetadataURL() + "\""
		}
		w.Header().Set("WWW-Authenticate", challenge)
	}
	status, code, message := decision.Public()
	writePublic(w, status, code, message)
}

func writePublic(w http.ResponseWriter, status int, code, message string) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(struct {
		Code    string `json:"code"`
		Message string `json:"message"`
	}{code, message})
}

func requestPeer(addr string) netip.Addr {
	host, _, err := net.SplitHostPort(addr)
	if err != nil {
		return netip.Addr{}
	}
	ip, _ := netip.ParseAddr(host)
	return ip.Unmap()
}

func isLocalHost(host string) bool {
	if name, _, err := net.SplitHostPort(host); err == nil {
		host = name
	}
	host = strings.Trim(host, "[]")
	if strings.EqualFold(host, "localhost") {
		return true
	}
	ip, err := netip.ParseAddr(host)
	return err == nil && ip.Unmap().IsLoopback()
}

func forwarded(r *http.Request) bool {
	for key := range r.Header {
		lower := strings.ToLower(key)
		if lower == "forwarded" || lower == "via" || lower == "x-real-ip" || strings.HasPrefix(lower, "x-forwarded-") {
			return true
		}
	}
	return false
}

func localOrigin(request *http.Request) bool {
	if request.Header.Get("Sec-Fetch-Site") == "cross-site" {
		return false
	}
	origin := request.Header.Get("Origin")
	if origin == "" {
		return true
	}
	parsed, err := url.Parse(origin)
	return err == nil && (parsed.Scheme == "http" || parsed.Scheme == "https") && strings.EqualFold(parsed.Host, request.Host)
}

func directLoopback(r *http.Request) bool {
	return requestPeer(r.RemoteAddr).IsLoopback() && isLocalHost(r.Host) && !forwarded(r)
}

func bearer(r *http.Request) string {
	values := r.Header.Values("Authorization")
	if len(values) != 1 {
		return ""
	}
	parts := strings.Fields(values[0])
	if len(parts) != 2 || !strings.EqualFold(parts[0], "Bearer") {
		return ""
	}
	return parts[1]
}

func admissionWriter(w http.ResponseWriter, r *http.Request) http.ResponseWriter {
	if original, ok := r.Context().Value(hostWriterKey{}).(http.ResponseWriter); ok {
		return original
	}
	return w
}

// Prevent HTTP/1 from draining an unread body before sending a host rejection.
func rejectUnreadBody(w http.ResponseWriter, r *http.Request) {
	if r.ProtoMajor == 1 && r.Body != nil && r.Body != http.NoBody {
		w.Header().Set("Connection", "close")
		_ = http.NewResponseController(admissionWriter(w, r)).SetReadDeadline(time.Now())
	}
}

func (rt *Runtime) admission(w http.ResponseWriter, r *http.Request, pattern string) (*http.Request, func(), bool) {
	if rt.draining.Load() {
		rejectUnreadBody(w, r)
		writePublic(w, 503, "groot.shutting_down", "Service is draining")
		return nil, nil, false
	}
	select {
	case rt.inflight <- struct{}{}:
	default:
		rejectUnreadBody(w, r)
		writePublic(w, 429, "groot.busy", "Too many requests")
		return nil, nil, false
	}
	limits := rt.limits.forPattern(pattern)
	ctx, cancel := context.WithTimeout(r.Context(), limits.RequestTimeout)
	release := func() { cancel(); <-rt.inflight }
	fail := func(status int, code, message string) (*http.Request, func(), bool) {
		release()
		rejectUnreadBody(w, r)
		writePublic(w, status, code, message)
		return nil, nil, false
	}
	if r.ContentLength > limits.BodyBytes {
		return fail(413, "groot.invalid_request", "Request body too large")
	}
	peer, proxied := requestPeer(r.RemoteAddr), forwarded(r)
	if rt.access == nil {
		cors, _ := r.Context().Value(corsOriginKey{}).(corsOrigin)
		if !peer.IsLoopback() || !isLocalHost(r.Host) || proxied ||
			!localOrigin(r) && (cors.origin == "" || cors.origin != r.Header.Get("Origin") ||
				cors.method != r.Method || cors.pattern != pattern) {
			return fail(401, "groot.unauthenticated", "Authentication required")
		}
	} else {
		var resource *access.MCPResource
		if pattern == "/mcp" {
			resource = rt.access.MCPResource()
		}
		reject := func(decision access.Decision) (*http.Request, func(), bool) {
			release()
			rejectUnreadBody(w, r)
			writeAccessFailure(w, decision, resource)
			return nil, nil, false
		}
		transport := "http"
		handle := bearer(r)
		_, public := rt.publicRoutes.Load(pattern)
		if pattern == "/mcp" {
			transport = "mcp"
			origins := r.Header.Values("Origin")
			if resource != nil && (len(origins) > 1 || len(origins) == 1 && origins[0] != resource.Origin()) {
				return reject(access.Forbidden)
			}
			public = len(r.Header.Values("Authorization")) == 0 && rt.tools.hasPublic(rt.access)
		} else {
			browser, decision := rt.access.BrowserRequest(ctx, r)
			if decision != access.Allow {
				return reject(decision)
			}
			ctx = browser
			if cookie, ok := access.SessionCookieHandle(ctx); ok {
				handle = cookie
			}
		}
		workspace := r.Header.Values("X-Groot-Workspace")
		if len(workspace) > 1 || (len(workspace) == 1 && (workspace[0] == "" || strings.ContainsRune(workspace[0], ','))) {
			return reject(access.Forbidden)
		}
		if len(r.Header.Values("Authorization")) > 1 {
			return reject(access.Unauthenticated)
		}
		if public {
			ctx = rt.access.Anonymous(ctx)
		} else {
			verified, decision := rt.access.Verify(ctx, access.Credentials{
				Bearer: handle, RequestedWorkspace: r.Header.Get("X-Groot-Workspace"), Transport: transport, Peer: peer, Proxied: proxied,
			})
			if decision != access.Allow {
				return reject(decision)
			}
			ctx = verified
		}
	}
	if r.Body != nil && r.Body != http.NoBody {
		deadline, _ := ctx.Deadline()
		original := admissionWriter(w, r)
		controller := http.NewResponseController(original)
		deadlineSet := controller.SetReadDeadline(deadline) == nil
		content, err := io.ReadAll(http.MaxBytesReader(original, r.Body, limits.BodyBytes))
		var tooLarge *http.MaxBytesError
		if errors.As(err, &tooLarge) {
			return fail(413, "groot.invalid_request", "Request body too large")
		}
		if err != nil {
			return fail(400, "groot.invalid_request", "Invalid request body")
		}
		_ = r.Body.Close()
		if deadlineSet {
			_ = controller.SetReadDeadline(time.Time{})
		}
		// OAuth clients need a transport challenge before JSON-RPC decodes
		// the tool's arguments. The SDK middleware checks the actual call
		// again, reusing only this request's cached operation decisions.
		if pattern == "/mcp" && rt.metadata != nil {
			if decision := rt.authorizeOAuthCall(ctx, content); decision != access.Allow {
				release()
				writeAccessFailure(w, decision, rt.access.MCPResource())
				return nil, nil, false
			}
		}
		r = r.Clone(ctx)
		r.Body = io.NopCloser(bytes.NewReader(content))
		return r, release, true
	}
	return r.WithContext(ctx), release, true
}

func (rt *Runtime) authorizeOAuthCall(ctx context.Context, content []byte) access.Decision {
	var call struct {
		Method string
		Params struct{ Name string }
	}
	if json.Unmarshal(content, &call) != nil || call.Method != "tools/call" {
		return access.Allow
	}
	tool, known := rt.tools()[call.Params.Name]
	if rt.access.Public(tool.explicit...) {
		return access.Allow
	}
	if access.IsAnonymous(ctx) {
		return access.Unauthenticated
	}
	if !known || len(tool.explicit) == 0 && rt.access.HasPublicOperations() {
		// Unknown and malformed tool registrations keep their native RPC
		// rejection. Never infer a permission exemption from a tool name.
		return access.Allow
	}
	return authorizeOperations(ctx, tool.id, tool.uses)
}
