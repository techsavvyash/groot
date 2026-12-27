package groot

import (
	"bufio"
	"context"
	"errors"
	"net"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/techsavvyash/groot/runtimes/go/internal/weburl"
)

// CORS allows explicitly listed browser origins on HTTP operations.
// A nil CORS setting leaves cross-origin handling to the application.
type CORS struct {
	AllowedOrigins   []string
	AllowedMethods   []string
	AllowedHeaders   []string
	ExposedHeaders   []string
	AllowCredentials bool
	MaxAge           time.Duration
}

type corsPolicy struct {
	origins     map[string]bool
	methods     map[string]bool
	headers     map[string]string
	exposed     string
	credentials bool
	maxAge      string
}

type corsOriginKey struct{}
type corsOrigin struct{ origin, method, pattern string }

const (
	corsMethod  = "Access-Control-Request-Method"
	corsHeaders = "Access-Control-Request-Headers"
)

func newCORSPolicy(config *CORS, production bool) (*corsPolicy, error) {
	if config == nil {
		return nil, nil
	}
	invalid := errors.New("invalid HTTP CORS settings")
	if len(config.AllowedOrigins) == 0 || len(config.AllowedOrigins) > 64 || len(config.AllowedMethods) > 64 ||
		len(config.AllowedHeaders) > 64 || len(config.ExposedHeaders) > 64 || config.MaxAge < 0 ||
		config.MaxAge > 24*time.Hour {
		return nil, invalid
	}
	c := &corsPolicy{origins: make(map[string]bool), methods: make(map[string]bool), credentials: config.AllowCredentials}
	for _, origin := range config.AllowedOrigins {
		if c.origins[origin] || (!weburl.Valid(origin, true) && (production || !weburl.LoopbackOrigin(origin))) {
			return nil, invalid
		}
		c.origins[origin] = true
	}
	methods := config.AllowedMethods
	if methods == nil {
		methods = []string{"GET", "HEAD", "POST", "PUT", "PATCH", "DELETE"}
	}
	if len(methods) == 0 {
		return nil, invalid
	}
	for _, method := range methods {
		if !validHTTPToken(method) || len(method) > 128 || method != strings.ToUpper(method) || c.methods[method] {
			return nil, invalid
		}
		c.methods[method] = true
	}
	headers := config.AllowedHeaders
	if headers == nil {
		headers = []string{"Authorization", "Content-Type", "X-Groot-Workspace"}
	}
	c.headers = make(map[string]string, len(headers))
	for _, name := range headers {
		key := strings.ToLower(name)
		if !validHTTPToken(name) || len(name) > 128 || c.headers[key] != "" {
			return nil, invalid
		}
		c.headers[key] = http.CanonicalHeaderKey(name)
	}
	exposed := make([]string, 0, len(config.ExposedHeaders))
	seen := make(map[string]bool)
	for _, name := range config.ExposedHeaders {
		canonical := http.CanonicalHeaderKey(name)
		if !validHTTPToken(name) || len(name) > 128 || seen[canonical] {
			return nil, invalid
		}
		exposed = append(exposed, canonical)
		seen[canonical] = true
	}
	c.exposed = strings.Join(exposed, ", ")
	if seconds := int64(config.MaxAge / time.Second); seconds > 0 {
		c.maxAge = strconv.FormatInt(seconds, 10)
	}
	return c, nil
}

func validHTTPToken(value string) bool {
	if value == "" || value == "*" {
		return false
	}
	for i := 0; i < len(value); i++ {
		b := value[i]
		if !(b >= 'a' && b <= 'z' || b >= 'A' && b <= 'Z' || b >= '0' && b <= '9' ||
			strings.IndexByte("!#$%&'*+-.^_`|~", b) >= 0) {
			return false
		}
	}
	return true
}

func (c *corsPolicy) wrap(rt *Runtime, next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if weburl.ReservedHTTPPath(r.URL.Path) {
			next.ServeHTTP(w, r)
			return
		}
		origins := r.Header.Values("Origin")
		methods := r.Header.Values(corsMethod)
		requested := r.Header.Values(corsHeaders)
		if r.Method == http.MethodOptions && (len(methods) != 0 || len(requested) != 0 ||
			len(origins) != 0 && (len(origins) != 1 || !sameOrigin(r, origins[0]))) {
			c.preflight(rt, w, r, origins, methods, requested)
			return
		}
		_, pattern := rt.mux.Handler(r)
		if _, business := rt.businessRoutes.Load(pattern); !business {
			next.ServeHTTP(w, r)
			return
		}
		addVary(w.Header(), "Origin")
		if len(origins) != 0 {
			if len(origins) != 1 || (!sameOrigin(r, origins[0]) && (!c.origins[origins[0]] || !c.methods[r.Method])) {
				rejectUnreadBody(w, r)
				writePublic(w, http.StatusForbidden, "groot.forbidden", "Access denied")
				return
			}
			origin := origins[0]
			if c.origins[origin] && c.methods[r.Method] {
				c.allowOrigin(w.Header(), origin)
				if c.exposed != "" {
					w.Header().Set("Access-Control-Expose-Headers", c.exposed)
				}
				r = r.WithContext(context.WithValue(r.Context(), corsOriginKey{}, corsOrigin{origin, r.Method, pattern}))
			}
		}
		next.ServeHTTP(corsResponse{w}, r)
		addVary(w.Header(), "Origin")
	})
}

func (c *corsPolicy) preflight(rt *Runtime, w http.ResponseWriter, r *http.Request, origins, methods, requested []string) {
	addVary(w.Header(), "Origin", corsMethod, corsHeaders)
	deny := func() {
		rejectUnreadBody(w, r)
		writePublic(w, http.StatusForbidden, "groot.forbidden", "Access denied")
	}
	if len(origins) != 1 || !c.origins[origins[0]] || len(methods) != 1 || !c.methods[methods[0]] ||
		rt.access == nil && !directLoopback(r) || (r.Body != nil && r.Body != http.NoBody) {
		deny()
		return
	}
	probe := *r
	probe.Method = methods[0]
	_, pattern := rt.mux.Handler(&probe)
	if _, business := rt.businessRoutes.Load(pattern); !business {
		deny()
		return
	}
	var accepted []string
	seen := make(map[string]bool)
	for _, line := range requested {
		for _, item := range strings.Split(line, ",") {
			name := c.headers[strings.ToLower(strings.TrimSpace(item))]
			if name == "" {
				deny()
				return
			}
			if !seen[name] {
				accepted = append(accepted, name)
				seen[name] = true
			}
		}
	}
	c.allowOrigin(w.Header(), origins[0])
	w.Header().Set("Access-Control-Allow-Methods", methods[0])
	if len(accepted) != 0 {
		w.Header().Set("Access-Control-Allow-Headers", strings.Join(accepted, ", "))
	}
	if c.maxAge != "" {
		w.Header().Set("Access-Control-Max-Age", c.maxAge)
	}
	w.WriteHeader(http.StatusNoContent)
}

func (c *corsPolicy) allowOrigin(headers http.Header, origin string) {
	headers.Set("Access-Control-Allow-Origin", origin)
	if c.credentials {
		headers.Set("Access-Control-Allow-Credentials", "true")
	}
}

func sameOrigin(r *http.Request, origin string) bool {
	scheme, port := "http://", ":80"
	if r.TLS != nil {
		scheme, port = "https://", ":443"
	}
	return origin == scheme+strings.TrimSuffix(strings.ToLower(r.Host), port)
}

func addVary(headers http.Header, names ...string) {
	for _, name := range names {
		found := false
		for _, values := range headers.Values("Vary") {
			for _, value := range strings.Split(values, ",") {
				if trimmed := strings.TrimSpace(value); trimmed == "*" || strings.EqualFold(trimmed, name) {
					found = true
				}
			}
		}
		if !found {
			headers.Add("Vary", name)
		}
	}
}

// Preserve Origin when an application middleware replaces Vary on a response.
type corsResponse struct{ http.ResponseWriter }

func (w corsResponse) Unwrap() http.ResponseWriter { return w.ResponseWriter }

func (w corsResponse) WriteHeader(status int) {
	addVary(w.Header(), "Origin")
	w.ResponseWriter.WriteHeader(status)
}

func (w corsResponse) Write(body []byte) (int, error) {
	addVary(w.Header(), "Origin")
	return w.ResponseWriter.Write(body)
}

func (w corsResponse) FlushError() error {
	addVary(w.Header(), "Origin")
	return http.NewResponseController(w.ResponseWriter).Flush()
}

func (w corsResponse) Flush() { _ = w.FlushError() }

func (w corsResponse) Hijack() (net.Conn, *bufio.ReadWriter, error) {
	return http.NewResponseController(w.ResponseWriter).Hijack()
}

func (w corsResponse) Push(target string, options *http.PushOptions) error {
	if pusher, ok := w.ResponseWriter.(http.Pusher); ok {
		return pusher.Push(target, options)
	}
	return http.ErrNotSupported
}
