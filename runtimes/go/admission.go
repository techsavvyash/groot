package groot

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"math"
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
}

func (limits Limits) defaults() (Limits, error) {
	if limits.BodyBytes == math.MaxInt64 || limits.BodyBytes < 0 || limits.Concurrent < 0 || limits.RequestTimeout < 0 || limits.ReadyTimeout < 0 || limits.DrainTimeout < 0 {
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
	return limits, nil
}

// ReadyCheck checks one dependency required by the active runtime graph.
type ReadyCheck func(context.Context) error

func (rt *Runtime) ready(w http.ResponseWriter, r *http.Request) {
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
	w.Header().Set("Content-Type", "application/json")
	_, _ = w.Write([]byte(`{"status":"ready"}`))
}

func writeAccessFailure(w http.ResponseWriter, decision access.Decision) {
	if decision == access.Unauthenticated {
		w.Header().Set("WWW-Authenticate", "Bearer")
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

func (rt *Runtime) admission(w http.ResponseWriter, r *http.Request) (*http.Request, func(), bool) {
	if rt.draining.Load() {
		writePublic(w, 503, "groot.shutting_down", "Service is draining")
		return nil, nil, false
	}
	select {
	case rt.inflight <- struct{}{}:
	default:
		writePublic(w, 429, "groot.busy", "Too many requests")
		return nil, nil, false
	}
	ctx, cancel := context.WithTimeout(r.Context(), rt.limits.RequestTimeout)
	release := func() { cancel(); <-rt.inflight }
	fail := func(status int, code, message string) (*http.Request, func(), bool) {
		release()
		writePublic(w, status, code, message)
		return nil, nil, false
	}
	if r.ContentLength > rt.limits.BodyBytes {
		return fail(413, "groot.invalid_request", "Request body too large")
	}
	peer, proxied := requestPeer(r.RemoteAddr), forwarded(r)
	if rt.access == nil {
		if !peer.IsLoopback() || !isLocalHost(r.Host) || proxied || !localOrigin(r) {
			return fail(401, "groot.unauthenticated", "Authentication required")
		}
	} else {
		reject := func(decision access.Decision) (*http.Request, func(), bool) {
			release()
			writeAccessFailure(w, decision)
			return nil, nil, false
		}
		transport := "http"
		if r.URL.Path == "/mcp" {
			transport = "mcp"
		}
		workspace := r.Header.Values("X-Groot-Workspace")
		if len(workspace) > 1 || (len(workspace) == 1 && (workspace[0] == "" || strings.ContainsRune(workspace[0], ','))) {
			return reject(access.Forbidden)
		}
		if len(r.Header.Values("Authorization")) > 1 {
			return reject(access.Unauthenticated)
		}
		verified, decision := rt.access.Verify(ctx, access.Credentials{
			Bearer: bearer(r), RequestedWorkspace: r.Header.Get("X-Groot-Workspace"), Transport: transport, Peer: peer, Proxied: proxied,
		})
		if decision != access.Allow {
			return reject(decision)
		}
		ctx = verified
	}
	if r.Body != nil && r.Body != http.NoBody {
		deadline, _ := ctx.Deadline()
		controller := http.NewResponseController(w)
		if controller.SetReadDeadline(deadline) == nil {
			defer controller.SetReadDeadline(time.Time{})
		}
		content, err := io.ReadAll(io.LimitReader(r.Body, rt.limits.BodyBytes+1))
		_ = r.Body.Close()
		if int64(len(content)) > rt.limits.BodyBytes {
			return fail(413, "groot.invalid_request", "Request body too large")
		}
		if err != nil {
			return fail(400, "groot.invalid_request", "Invalid request body")
		}
		r = r.Clone(ctx)
		r.Body = io.NopCloser(bytes.NewReader(content))
		return r, release, true
	}
	return r.WithContext(ctx), release, true
}
