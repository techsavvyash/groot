package groot

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"mime/multipart"
	"net"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/danielgtaylor/huma/v2"
	"github.com/techsavvyash/groot/runtimes/go/access"
	"github.com/techsavvyash/groot/runtimes/go/transport"
)

const testWebOrigin = "https://books.example.test"

func webRequest(method, path string, body io.Reader) *http.Request {
	request := httptest.NewRequest(method, "http://localhost"+path, body)
	request.RemoteAddr = "127.0.0.1:5555"
	return request
}

func TestDevCORSProbeUsesOnlyHealthyPrivateReadiness(t *testing.T) {
	t.Setenv("GROOT_DEV_CORS_PROBE", "dev-probe")
	rt, err := New(Config{CORS: &CORS{AllowedOrigins: []string{testWebOrigin}}})
	if err != nil {
		t.Fatal(err)
	}
	for _, probe := range []string{"", "wrong", "dev-probe"} {
		for _, path := range []string{"/healthz", "/readyz"} {
			r := webRequest("GET", path, nil)
			if probe != "" {
				r.Header.Set("X-Groot-Dev-Probe", probe)
			}
			w := httptest.NewRecorder()
			rt.ServeHTTP(w, r)
			want := ""
			if path == "/readyz" && probe == "dev-probe" {
				want = testWebOrigin
			}
			if w.Code != 200 || w.Header().Get("X-Groot-Dev-Origins") != want || strings.Contains(w.Body.String(), "dev-probe") {
				t.Fatalf("unexpected probe response for %s: %v", path, w.Result())
			}
		}
	}
	rt.draining.Store(true)
	r := webRequest("GET", "/readyz", nil)
	r.Header.Set("X-Groot-Dev-Probe", "dev-probe")
	w := httptest.NewRecorder()
	rt.ServeHTTP(w, r)
	if w.Code != 503 || w.Header().Get("X-Groot-Dev-Origins") != "" {
		t.Fatalf("unhealthy revision advertised origins")
	}
}

func TestCORSWrapsMiddlewareAndAdmission(t *testing.T) {
	var authentications atomic.Int32
	policy := &access.Policy{
		Authenticate: func(_ context.Context, c access.Credentials) (access.Principal, error) {
			authentications.Add(1)
			switch c.Bearer {
			case "owner", "denied":
				return access.Principal{Subject: c.Bearer}, nil
			case "unavailable":
				return access.Principal{}, errors.New("private backend")
			default:
				return access.Principal{}, access.ErrUnauthenticated
			}
		},
		Authorize: func(_ context.Context, principal access.Principal, _ string) (bool, error) {
			return principal.Subject == "owner", nil
		},
	}
	mark := func(label string) func(http.Handler) http.Handler {
		return func(next http.Handler) http.Handler {
			return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Header.Get("Origin") == testWebOrigin && r.URL.Path == "/bills/42" &&
					w.Header().Get("Access-Control-Allow-Origin") != testWebOrigin {
					t.Error("CORS did not wrap application middleware")
				}
				w.Header().Add("X-Middleware", label)
				w.Header().Set("Vary", "Accept")
				next.ServeHTTP(w, r)
			})
		}
	}
	options := &CORS{
		AllowedOrigins: []string{testWebOrigin}, ExposedHeaders: []string{"x-response-id"},
		AllowCredentials: true, MaxAge: 10 * time.Minute,
	}
	middlewares := []func(http.Handler) http.Handler{mark("outer"), mark("inner")}
	rt, err := New(Config{Access: policy, CORS: options, HTTPMiddleware: middlewares, Limits: Limits{BodyBytes: 16, Concurrent: 1}})
	if err != nil {
		t.Fatal(err)
	}
	options.AllowedOrigins[0] = "https://untrusted.example.test"
	options.ExposedHeaders[0] = "x-placeholder"
	middlewares[0] = nil
	huma.Get(rt.HTTP, "/bills/{id}", func(context.Context, *struct {
		ID string `path:"id"`
	}) (*struct{}, error) {
		return &struct{}{}, nil
	})
	started, release := make(chan struct{}), make(chan struct{})
	huma.Get(rt.HTTP, "/hold", func(ctx context.Context, _ *struct{}) (*struct{}, error) {
		close(started)
		select {
		case <-ctx.Done():
		case <-release:
		}
		return &struct{}{}, nil
	})
	if err := rt.mountTransports([]transport.Declaration{transport.Custom("events", func(host transport.Host) error {
		return host.Handle("POST /callback", "operation:events/receive", http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			w.WriteHeader(http.StatusNoContent)
		}))
	})}); err != nil {
		t.Fatal(err)
	}
	invoke := func(method, path, origin, credential string, body io.Reader, headers ...string) *httptest.ResponseRecorder {
		t.Helper()
		req := webRequest(method, path, body)
		if origin != "" {
			req.Header.Add("Origin", origin)
		}
		if credential != "" {
			req.Header.Add("Authorization", "Bearer "+credential)
		}
		for i := 0; i < len(headers); i += 2 {
			req.Header.Add(headers[i], headers[i+1])
		}
		w := httptest.NewRecorder()
		rt.ServeHTTP(w, req)
		return w
	}
	checkActual := func(w *httptest.ResponseRecorder, want int) {
		t.Helper()
		headers := w.Result().Header
		if w.Code != want || headers.Get("Access-Control-Allow-Origin") != testWebOrigin ||
			headers.Get("Access-Control-Allow-Credentials") != "true" || headers.Get("Access-Control-Expose-Headers") != "X-Response-Id" ||
			!reflect.DeepEqual(headers.Values("X-Middleware"), []string{"outer", "inner"}) ||
			!reflect.DeepEqual(headers.Values("Vary"), []string{"Accept", "Origin"}) {
			t.Fatalf("HTTP response %d wanted %d, headers = %v", w.Code, want, headers)
		}
	}
	checkActual(invoke("GET", "/bills/42", testWebOrigin, "", nil), 401)
	checkActual(invoke("GET", "/bills/42", testWebOrigin, "denied", nil), 403)
	checkActual(invoke("GET", "/bills/42", testWebOrigin, "unavailable", nil), 503)
	checkActual(invoke("GET", "/bills/42", testWebOrigin, "owner", nil), 204)
	checkActual(invoke("POST", "/callback", testWebOrigin, "owner", strings.NewReader(strings.Repeat("b", 17))), 413)
	checkActual(invoke("POST", "/callback", testWebOrigin, "owner", nil), 204)

	done := make(chan struct{})
	go func() {
		defer close(done)
		invoke("GET", "/hold", "", "owner", nil)
	}()
	defer func() { close(release); <-done }()
	select {
	case <-started:
	case <-time.After(time.Second):
		t.Fatal("handler did not occupy the only admission slot")
	}
	count := authentications.Load()
	preflight := invoke("OPTIONS", "/callback", testWebOrigin, "", nil, corsMethod, "POST", corsHeaders, "authorization, X-Groot-Workspace")
	if preflight.Code != 204 || preflight.Header().Get("Access-Control-Allow-Origin") != testWebOrigin ||
		preflight.Header().Get("Access-Control-Allow-Methods") != "POST" ||
		preflight.Header().Get("Access-Control-Allow-Headers") != "Authorization, X-Groot-Workspace" ||
		preflight.Header().Get("Access-Control-Max-Age") != "600" || preflight.Header().Get("X-Middleware") != "" ||
		!reflect.DeepEqual(preflight.Header().Values("Vary"), []string{"Origin", corsMethod, corsHeaders}) ||
		authentications.Load() != count {
		t.Fatalf("invalid preflight before admission: %d %v", preflight.Code, preflight.Header())
	}
	checkActual(invoke("GET", "/bills/42", testWebOrigin, "owner", nil), 429)
	rt.draining.Store(true)
	checkActual(invoke("GET", "/bills/42", testWebOrigin, "owner", nil), 503)

	for _, tc := range []struct {
		path, origin string
		headers      []string
	}{
		{"/callback", testWebOrigin, []string{corsMethod, "GET"}},
		{"/callback", testWebOrigin, []string{corsMethod, "POST", corsHeaders, "x-untrusted"}},
		{"/callback", testWebOrigin, []string{corsMethod, "POST", corsHeaders, "Authorization,"}},
		{"/callback", testWebOrigin, []string{corsMethod, "POST", corsMethod, "POST"}},
		{"/callback", testWebOrigin, []string{corsMethod, "POST", "Origin", testWebOrigin}},
		{"/callback", "", []string{corsMethod, "POST"}},
		{"/callback", "https://untrusted.example.test", []string{corsMethod, "POST"}},
		{"/unknown", testWebOrigin, []string{corsMethod, "POST"}},
	} {
		w := invoke("OPTIONS", tc.path, tc.origin, "", nil, tc.headers...)
		if w.Code != 403 || w.Header().Get("Access-Control-Allow-Origin") != "" || w.Header().Get("X-Middleware") != "" {
			t.Errorf("invalid preflight: %d %v", w.Code, w.Header())
		}
	}
	if w := invoke("GET", "/bills/42", "https://untrusted.example.test", "owner", nil); w.Code != 403 ||
		w.Header().Get("Access-Control-Allow-Origin") != "" || w.Header().Get("X-Middleware") != "" {
		t.Fatalf("unconfigured origin reached middleware: %d %v", w.Code, w.Header())
	}
	for _, path := range []string{"/healthz", "/readyz", "/mcp", "/.well-known/oauth-protected-resource/mcp", "/unknown"} {
		w := invoke("GET", path, testWebOrigin, "", nil)
		if w.Header().Get("Access-Control-Allow-Origin") != "" ||
			!reflect.DeepEqual(w.Header().Values("X-Middleware"), []string{"outer", "inner"}) {
			t.Errorf("CORS or middleware scope wrong for %s: %v", path, w.Header())
		}
	}
}

func TestCORSRespectsLoopbackAndSessionGuards(t *testing.T) {
	const localUI = "http://localhost:3000"
	rt, err := New(Config{CORS: &CORS{AllowedOrigins: []string{localUI}, AllowedHeaders: []string{}}})
	if err != nil {
		t.Fatal(err)
	}
	huma.Get(rt.HTTP, "/status", func(context.Context, *struct{}) (*struct{}, error) { return &struct{}{}, nil })
	for _, tc := range []struct {
		method, origin, requestHeader string
		proxy                         bool
		want                          int
	}{
		{"GET", localUI, "", false, 204},
		{"GET", localUI, "", true, 401},
		{"GET", "http://localhost", "", false, 204},
		{"GET", "https://untrusted.example.test", "", false, 403},
		{"OPTIONS", localUI, "", false, 204},
		{"OPTIONS", localUI, "Authorization", false, 403},
		{"OPTIONS", localUI, "", true, 403},
	} {
		r := webRequest(tc.method, "/status", nil)
		r.Header.Set("Origin", tc.origin)
		if tc.method == "OPTIONS" {
			r.Header.Set(corsMethod, "GET")
		}
		if tc.requestHeader != "" {
			r.Header.Set(corsHeaders, tc.requestHeader)
		}
		if tc.proxy {
			r.Header.Set("X-Forwarded-For", "127.0.0.1")
		}
		w := httptest.NewRecorder()
		rt.ServeHTTP(w, r)
		if w.Code != tc.want || w.Header().Get("Access-Control-Allow-Credentials") != "" ||
			w.Header().Get("Access-Control-Max-Age") != "" || w.Header().Get("Access-Control-Allow-Headers") != "" {
			t.Errorf("loopback %s %s: %d %v", tc.method, tc.origin, w.Code, w.Header())
		}
	}
	authenticate := func(ctx context.Context, c access.Credentials) (context.Context, access.Principal, access.RequestCheck, error) {
		if c.Bearer != "session" {
			return ctx, access.Principal{}, nil, access.ErrUnauthenticated
		}
		return ctx, access.Principal{Subject: "owner"}, func(context.Context, string) error { return nil }, nil
	}
	policy, err := access.NewScopedPolicy(authenticate, access.Options{
		SessionCookie: &access.SessionCookie{Name: "books", Origins: []string{testWebOrigin}},
	})
	if err != nil {
		t.Fatal(err)
	}
	rt, err = New(Config{Access: policy, CORS: &CORS{AllowedOrigins: []string{testWebOrigin, "https://other.example.test"}, AllowCredentials: true}})
	if err != nil {
		t.Fatal(err)
	}
	huma.Post(rt.HTTP, "/session", func(context.Context, *struct{}) (*struct{}, error) { return &struct{}{}, nil })
	for _, tc := range []struct {
		origin, fetchSite string
		status            int
	}{
		{testWebOrigin, "same-site", 204},
		{testWebOrigin, "cross-site", 403},
		{"https://other.example.test", "same-site", 403},
	} {
		r := webRequest("POST", "/session", nil)
		r.Header.Set("Origin", tc.origin)
		r.Header.Set("Sec-Fetch-Site", tc.fetchSite)
		r.Header.Set("Cookie", "books=session")
		w := httptest.NewRecorder()
		rt.ServeHTTP(w, r)
		if w.Code != tc.status || w.Header().Get("Access-Control-Allow-Origin") != tc.origin {
			t.Errorf("cookie %v: %d %v", tc, w.Code, w.Header())
		}
	}
}

type opaqueHostWriter struct{ http.ResponseWriter }

func TestHTTPRouteLimitIncludesMultipartEnvelope(t *testing.T) {
	content := bytes.Repeat([]byte{0, 13, 10, 128, 255}, 256<<10)
	var body bytes.Buffer
	form := multipart.NewWriter(&body)
	part, err := form.CreateFormFile("attachment", "bill.bin")
	if err != nil {
		t.Fatal(err)
	}
	if _, err = part.Write(content); err != nil {
		t.Fatal(err)
	}
	if err = form.Close(); err != nil {
		t.Fatal(err)
	}
	rt, err := New(Config{Limits: Limits{HTTPRoutes: map[string]RequestLimits{
		"POST /bills/{id}/attachments": {BodyBytes: int64(body.Len())},
	}}})
	if err != nil {
		t.Fatal(err)
	}
	type attachment struct {
		File huma.FormFile `form:"attachment" contentType:"application/octet-stream" required:"true"`
	}
	type input struct {
		ID      string `path:"id"`
		RawBody huma.MultipartFormFiles[attachment]
	}
	calls := 0
	huma.Post(rt.HTTP, "/bills/{id}/attachments", func(ctx context.Context, in *input) (*struct{}, error) {
		calls++
		file := in.RawBody.Data().File
		got, err := io.ReadAll(file)
		if err != nil || in.ID != "42" || file.Filename != "bill.bin" || !bytes.Equal(got, content) {
			t.Fatalf("multipart attachment changed during admission: %d bytes, %v", len(got), err)
		}
		return nil, nil
	})
	for _, tc := range []struct {
		extra string
		want  int
	}{{"", 204}, {"x", 413}} {
		// An unknown length forces admission to check the whole envelope.
		req := webRequest("POST", "/bills/42/attachments", io.MultiReader(bytes.NewReader(body.Bytes()), strings.NewReader(tc.extra)))
		req.Header.Set("Content-Type", form.FormDataContentType())
		w := httptest.NewRecorder()
		rt.ServeHTTP(w, req)
		if w.Code != tc.want {
			t.Fatalf("multipart response = %d, want %d: %s", w.Code, tc.want, w.Body)
		}
	}
	if calls != 1 {
		t.Fatalf("handler ran %d times, want 1", calls)
	}
}

func TestHTTPRouteOverridesUseNativePatternsAndDeadlines(t *testing.T) {
	const large = 1200 << 10
	routes := map[string]RequestLimits{
		"POST /bills/{id}/files": {BodyBytes: large, RequestTimeout: 700 * time.Millisecond},
		"POST /callback/{id}":    {BodyBytes: 120},
	}
	rt, err := New(Config{
		Limits: Limits{BodyBytes: 64, RequestTimeout: 60 * time.Millisecond, HTTPRoutes: routes},
		HTTPMiddleware: []func(http.Handler) http.Handler{func(next http.Handler) http.Handler {
			return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				next.ServeHTTP(opaqueHostWriter{w}, r)
			})
		}},
	})
	if err != nil {
		t.Fatal(err)
	}
	routes["POST /bills/{id}/files"] = RequestLimits{BodyBytes: 1}
	routes["POST /unregistered"] = RequestLimits{BodyBytes: 1}
	type upload struct {
		ID   string `path:"id"`
		Body struct {
			Data string `json:"data"`
		}
	}
	huma.Post(rt.HTTP, "/bills/{id}/files", func(ctx context.Context, in *upload) (*struct{}, error) {
		deadline, ok := ctx.Deadline()
		if !ok || time.Until(deadline) < 100*time.Millisecond || in.ID != "42" {
			t.Error("native upload did not receive its override deadline and path parameter")
		}
		return &struct{}{}, nil
	})
	huma.Post(rt.HTTP, "/other", func(context.Context, *struct{ Body struct{ Data string } }) (*struct{}, error) {
		return &struct{}{}, nil
	})
	if err := rt.mountTransports([]transport.Declaration{transport.Custom("events", func(host transport.Host) error {
		return host.Handle("POST /callback/{id}", "operation:events/receive", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			deadline, ok := r.Context().Deadline()
			if !ok || time.Until(deadline) > 60*time.Millisecond || r.PathValue("id") != "42" {
				t.Error("custom route did not inherit the global deadline or receive its path parameter")
			}
			w.WriteHeader(http.StatusNoContent)
		}))
	})}); err != nil {
		t.Fatal(err)
	}
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan error, 1)
	go func() { done <- rt.Serve(ctx, listener) }()
	defer func() {
		cancel()
		if err := <-done; err != nil {
			t.Error(err)
		}
	}()
	client := &http.Client{Timeout: 2 * time.Second}
	const prefix, suffix = `{"data":"`, `"}`
	body := prefix + strings.Repeat("a", large-len(prefix)-len(suffix)) + suffix
	for _, tc := range []struct {
		path, body string
		chunked    bool
		status     int
	}{
		{"/bills/42/files", body, false, 204},
		{"/bills/42/files", body, true, 204},
		{"/bills/42/files", body + " ", true, 413},
		{"/other", strings.Repeat("x", 65), true, 413},
		{"/callback/42", strings.Repeat("x", 120), true, 204},
		{"/callback/42", strings.Repeat("x", 121), true, 413},
	} {
		reader := strings.NewReader(tc.body)
		var source io.Reader = reader
		if tc.chunked {
			source = struct{ io.Reader }{reader}
		}
		resp, err := client.Post("http://"+listener.Addr().String()+tc.path, "application/json", source)
		if err != nil {
			t.Fatal(err)
		}
		_ = resp.Body.Close()
		if resp.StatusCode != tc.status {
			t.Errorf("%s (%d bytes, chunked %t): %d wanted %d", tc.path, len(tc.body), tc.chunked, resp.StatusCode, tc.status)
		}
	}

	for _, tc := range []struct {
		path, delayed string
		length, want  int
	}{
		{"/other", "", 12, 400},
		{"/other", "", 65, 413},
		{"/bills/42/files", `"data":"hello"}`, 16, 204},
	} {
		// A middleware wrapper without Unwrap must not disable the socket
		// deadline. Hold part of the body past the default deadline.
		func() {
			conn, err := net.Dial("tcp", listener.Addr().String())
			if err != nil {
				t.Fatal(err)
			}
			defer conn.Close()
			if err := conn.SetDeadline(time.Now().Add(time.Second)); err != nil {
				t.Fatal(err)
			}
			if _, err := fmt.Fprintf(conn, "POST %s HTTP/1.1\r\nHost: %s\r\nContent-Length: %d\r\nContent-Type: application/json\r\n\r\n{", tc.path, listener.Addr(), tc.length); err != nil {
				t.Fatal(err)
			}
			if tc.delayed != "" {
				time.Sleep(120 * time.Millisecond)
				if _, err := io.WriteString(conn, tc.delayed); err != nil {
					t.Fatal(err)
				}
			}
			resp, err := http.ReadResponse(bufio.NewReader(conn), nil)
			if err != nil {
				t.Fatalf("admission did not bound the body read for %s: %v", tc.path, err)
			}
			_ = resp.Body.Close()
			if resp.StatusCode != tc.want {
				t.Fatalf("slow body for %s: %d wanted %d", tc.path, resp.StatusCode, tc.want)
			}
		}()
	}
}

func TestGoHostOptionsRejectInvalidSettings(t *testing.T) {
	for _, tc := range []struct {
		name string
		edit func(*CORS)
	}{
		{"wildcard", func(c *CORS) { c.AllowedOrigins = []string{"*"} }},
		{"path", func(c *CORS) { c.AllowedOrigins = []string{testWebOrigin + "/"} }},
		{"duplicate origin", func(c *CORS) { c.AllowedOrigins = append(c.AllowedOrigins, testWebOrigin) }},
		{"plaintext remote", func(c *CORS) { c.AllowedOrigins = []string{"http://books.example.test"} }},
		{"missing methods", func(c *CORS) { c.AllowedMethods = []string{} }},
		{"lowercase method", func(c *CORS) { c.AllowedMethods = []string{"get"} }},
		{"duplicate methods", func(c *CORS) { c.AllowedMethods = []string{"GET", "GET"} }},
		{"duplicate headers", func(c *CORS) { c.AllowedHeaders = []string{"Content-Type", "content-type"} }},
		{"malformed header", func(c *CORS) { c.ExposedHeaders = []string{"Bad\r\nHeader"} }},
		{"max age too long", func(c *CORS) { c.MaxAge = 24*time.Hour + time.Second }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cors := &CORS{AllowedOrigins: []string{testWebOrigin}}
			tc.edit(cors)
			if _, err := New(Config{CORS: cors}); err == nil {
				t.Fatal("invalid CORS was accepted")
			}
		})
	}
	t.Setenv("GROOT_ENV", "production")
	if _, err := New(Config{CORS: &CORS{AllowedOrigins: []string{"http://localhost:3000"}}}); err == nil {
		t.Fatal("HTTP loopback browser origin accepted in production")
	}
	for _, key := range []string{"/bills", "GET example.test/bills", "get /bills", "POST /mcp", "GET /bills/{broken", "GET /bills?counter=1"} {
		if _, err := New(Config{Limits: Limits{HTTPRoutes: map[string]RequestLimits{key: {BodyBytes: 1}}}}); err == nil {
			t.Errorf("invalid request limit key accepted: %s", key)
		}
	}
	if _, err := New(Config{Limits: Limits{HTTPRoutes: map[string]RequestLimits{"POST /body": {RequestTimeout: -1}}}}); err == nil {
		t.Error("negative route deadline was accepted")
	}
	if _, err := New(Config{HTTPMiddleware: []func(http.Handler) http.Handler{nil}}); err == nil {
		t.Error("nil HTTP middleware was accepted")
	}
	if _, err := New(Config{HTTPMiddleware: []func(http.Handler) http.Handler{func(http.Handler) http.Handler { return nil }}}); err == nil {
		t.Error("middleware returning a nil handler was accepted")
	}
	if _, err := New(Config{MCPStdio: true, HTTPMiddleware: []func(http.Handler) http.Handler{func(handler http.Handler) http.Handler {
		t.Error("HTTP middleware initialized in stdio mode")
		return handler
	}}}); err != nil {
		t.Fatal(err)
	}
}

func TestHTTPRouteOverridesRejectUnregisteredPatternsAndNativeClamps(t *testing.T) {
	const limit = 2 << 20
	config := Config{Limits: Limits{HTTPRoutes: map[string]RequestLimits{"POST /v1/bills/{id}/files": {BodyBytes: limit}}}}
	rt, err := New(config)
	if err != nil {
		t.Fatal(err)
	}
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 100*time.Millisecond)
	defer cancel()
	if err := rt.Serve(ctx, listener); err == nil || !strings.Contains(err.Error(), "unregistered route") {
		t.Fatalf("unmatched route override reached the listener: %v", err)
	}

	for _, nativeLimit := range []int64{0, limit + 1} {
		rt, err := New(config)
		if err != nil {
			t.Fatal(err)
		}
		huma.Register(huma.NewGroup(rt.HTTP, "/v1"), huma.Operation{
			Method: "POST", Path: "/bills/{id}/files", MaxBodyBytes: nativeLimit,
		}, func(context.Context, *struct {
			ID   string `path:"id"`
			Body struct{ Data string }
		}) (*struct{}, error) {
			return &struct{}{}, nil
		})
		err = rt.checkHTTPRouteLimits()
		if nativeLimit == 0 && (err == nil || !strings.Contains(err.Error(), "Huma MaxBodyBytes")) || nativeLimit != 0 && err != nil {
			t.Fatalf("grouped body limit %d: %v", nativeLimit, err)
		}
	}
}
