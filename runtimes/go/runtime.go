// Package groot hosts Huma and MCP on one HTTP listener, or MCP over stdio.
// Application dependencies are supplied by a generated constructor at startup.
package groot

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"net"
	"net/http"
	"os"
	"os/signal"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"

	"github.com/danielgtaylor/huma/v2"
	"github.com/danielgtaylor/huma/v2/adapters/humago"
	"github.com/modelcontextprotocol/go-sdk/auth"
	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/modelcontextprotocol/go-sdk/oauthex"
	"github.com/techsavvyash/groot/runtimes/go/access"
	"github.com/techsavvyash/groot/runtimes/go/config"
	"github.com/techsavvyash/groot/runtimes/go/fault"
	"github.com/techsavvyash/groot/runtimes/go/httpx"
	"github.com/techsavvyash/groot/runtimes/go/telemetry"
	"github.com/techsavvyash/groot/runtimes/go/transport"
)

type Config struct {
	Name string
	Addr string
	// DisableDocs removes the interactive docs and machine-readable spec.
	DisableDocs bool
	// MCPStdio selects a single MCP session over stdin and stdout in Run.
	// In this mode, all application diagnostics must go to stderr.
	MCPStdio bool
	// DisableHTTP and DisableMCP hide the corresponding public transport.
	DisableHTTP    bool
	DisableMCP     bool
	Telemetry      telemetry.Options
	Access         *access.Policy
	Limits         Limits
	HTTPMiddleware []func(http.Handler) http.Handler
	CORS           *CORS
	Readiness      []ReadyCheck

	startup          context.Context
	settings         *config.Store
	configDirectory  string
	nameFromManifest string
	liveSink         func(telemetry.Observation)
}

type Runtime struct {
	HTTP             huma.API
	MCP              *mcp.Server
	mux              *http.ServeMux
	host             http.Handler
	hasMiddleware    bool
	httpEnabled      bool
	businessRoutes   sync.Map
	routeLimitErrors sync.Map
	faults           *fault.Registry
	settings         *config.Store
	telemetry        *telemetry.Recorder
	access           *access.Policy
	publicRoutes     sync.Map
	tools            toolCatalog
	metadata         http.Handler
	limits           Limits
	readiness        []ReadyCheck
	inflight         chan struct{}
	draining         atomic.Bool
	rejectedRoute    atomic.Bool
	transports       []transport.Declaration
}

func New(config Config, catalogs ...fault.Catalog) (*Runtime, error) {
	limits, err := config.Limits.defaults()
	if err != nil {
		return nil, err
	}
	cors, err := newCORSPolicy(config.CORS, os.Getenv("GROOT_ENV") == "production")
	if err != nil {
		return nil, err
	}
	for _, middleware := range config.HTTPMiddleware {
		if middleware == nil {
			return nil, errors.New("HTTP middleware cannot be nil")
		}
	}
	var policy *access.Policy
	if config.Access != nil {
		if err := config.Access.Validate(); err != nil {
			return nil, err
		}
		verified := *config.Access
		policy = &verified
	}
	registry, err := fault.New(catalogs...)
	if err != nil {
		return nil, err
	}
	if config.Name == "" {
		config.Name = "Groot"
	}
	options := config.Telemetry
	if config.liveSink != nil {
		sink := options.Sink
		options.Sink = func(event telemetry.Observation) {
			config.liveSink(event)
			if sink != nil {
				sink(event)
			}
		}
	}
	recorder, err := telemetry.New(options)
	if err != nil {
		return nil, err
	}
	mux := http.NewServeMux()
	cfg := huma.DefaultConfig(config.Name, "1.0.0")
	// Keep the wire representation identical to the Go DTO. Huma's default
	// hook otherwise inserts a $schema property in JSON responses.
	cfg.CreateHooks = nil
	httpx.Configure(&cfg)
	cfg.SchemasPath = ""
	cfg.OpenAPI.OpenAPI = "3.1.1"
	if config.DisableDocs || config.DisableHTTP || policy != nil {
		cfg.DocsPath = ""
		cfg.OpenAPIPath = ""
	}
	httpMux := mux
	if config.DisableHTTP {
		httpMux = http.NewServeMux()
	}
	api := humago.New(httpMux, cfg)
	observeHTTP(api, config.Name, registry, recorder, policy)
	server := mcp.NewServer(&mcp.Implementation{Name: config.Name, Version: cfg.Info.Version}, nil)
	if config.settings != nil {
		server.AddReceivingMiddleware(func(next mcp.MethodHandler) mcp.MethodHandler {
			return func(ctx context.Context, method string, request mcp.Request) (mcp.Result, error) {
				return next(config.settings.Pin(ctx), method, request)
			}
		})
	}
	tools := sync.OnceValue(func() map[string]toolObservation { return toolObservations(server, config.Name) })
	server.AddReceivingMiddleware(observeMCP(tools, config.Name, registry, recorder, policy, config.MCPStdio))
	if !config.DisableMCP {
		mux.Handle("/mcp", mcp.NewStreamableHTTPHandler(
			func(*http.Request) *mcp.Server { return server },
			&mcp.StreamableHTTPOptions{Stateless: true, JSONResponse: true},
		))
	}
	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"status":"ok"}`))
	})
	rt := &Runtime{
		HTTP: api, MCP: server, mux: mux, faults: registry, settings: config.settings, telemetry: recorder,
		httpEnabled: !config.DisableHTTP,
		tools:       tools, access: policy, limits: limits, readiness: append([]ReadyCheck(nil), config.Readiness...), inflight: make(chan struct{}, limits.Concurrent),
	}
	rt.HTTP = businessAPI{API: api, adapter: &businessAdapter{Adapter: api.Adapter(), runtime: rt}}
	rt.host = http.HandlerFunc(rt.serveHTTP)
	if !config.MCPStdio {
		for i := len(config.HTTPMiddleware) - 1; i >= 0; i-- {
			rt.host = config.HTTPMiddleware[i](rt.host)
			if rt.host == nil {
				return nil, errors.New("HTTP middleware returned no handler")
			}
		}
		rt.hasMiddleware = len(config.HTTPMiddleware) != 0
		if cors != nil {
			rt.host = cors.wrap(rt, rt.host)
		}
	}
	// Only the supervisor that started this development revision can read
	// its origin list. The ordinary readiness endpoint keeps its public shape.
	probe := os.Getenv("GROOT_DEV_CORS_PROBE")
	var origins string
	if cors != nil && probe != "" {
		origins = strings.Join(slices.Sorted(maps.Keys(cors.origins)), ",")
	}
	mux.HandleFunc("GET /readyz", func(w http.ResponseWriter, r *http.Request) {
		rt.ready(w, r, probe, origins)
	})
	if policy != nil {
		if resource := policy.MCPResource(); resource != nil && !config.DisableMCP {
			rt.metadata = auth.ProtectedResourceMetadataHandler(&oauthex.ProtectedResourceMetadata{
				Resource: resource.Resource, AuthorizationServers: resource.AuthorizationServers,
				ScopesSupported: resource.ScopesSupported, BearerMethodsSupported: []string{"header"},
			})
		}
		AnnotateAccess(rt)
	}
	return rt, nil
}

func (rt *Runtime) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if rt.hasMiddleware {
		r = r.WithContext(context.WithValue(r.Context(), hostWriterKey{}, w))
	}
	rt.host.ServeHTTP(w, r)
}

func (rt *Runtime) serveHTTP(w http.ResponseWriter, r *http.Request) {
	if rt.rejectedRoute.Load() {
		rejectUnreadBody(w, r)
		writePublic(w, http.StatusServiceUnavailable, "groot.internal", "Service unavailable")
		return
	}
	if rt.metadata != nil && r.URL.Path == access.ResourceMetadataPath {
		rt.metadata.ServeHTTP(w, r)
		return
	}
	// A host-qualified custom route can win over a hostless management
	// route. Skip admission only when ServeMux selected the management route.
	_, pattern := rt.mux.Handler(r)
	if pattern == "" || r.Method == "GET" && (pattern == "GET /healthz" || pattern == "GET /readyz") {
		rt.mux.ServeHTTP(w, r)
		return
	}
	if _, invalid := rt.routeLimitErrors.Load(pattern); invalid {
		rejectUnreadBody(w, r)
		writePublic(w, http.StatusServiceUnavailable, "groot.internal", "Service unavailable")
		return
	}
	r, release, allowed := rt.admission(w, r, pattern)
	if !allowed {
		return
	}
	defer release()
	ctx := rt.faults.WithContext(r.Context())
	if rt.settings != nil {
		ctx = rt.settings.Pin(ctx)
	}
	rt.mux.ServeHTTP(w, r.WithContext(ctx))
}

// Run builds the graph once, serves requests until shutdown, then runs the
// generated cleanup. Set GROOT_MCP_STDIO=true to skip the HTTP listener.
func Run(build func(Config) (*Runtime, func(), error)) error {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	cfg, err := hostConfig(ctx)
	if err != nil {
		return err
	}
	live, closeLive := telemetry.OpenLiveSink(os.Getenv("GROOT_LIVE_FD"))
	defer closeLive()
	cfg.liveSink = live
	if cfg.Addr == "" {
		cfg.Addr = "127.0.0.1:8080"
	}
	rt, cleanup, err := build(cfg)
	var stopTransports []func()
	transportContext, cancelTransports := context.WithCancel(context.WithoutCancel(ctx))
	defer func() {
		cancelTransports()
		for index := len(stopTransports) - 1; index >= 0; index-- {
			stopTransport(stopTransports[index])
		}
		if rt != nil && rt.telemetry != nil {
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			if err := rt.telemetry.Flush(ctx); err != nil {
				fmt.Fprintln(os.Stderr, "Groot telemetry flush failed")
			}
		}
		if cleanup != nil {
			cleanup()
		}
	}()
	if err != nil {
		return err
	}
	if rt == nil {
		return errors.New("application builder returned no runtime")
	}
	if rt.rejectedRoute.Load() {
		return errReservedRoute
	}
	if ctx.Err() != nil {
		return nil
	}
	if rt.settings != nil {
		watch, cancel := context.WithCancel(ctx)
		defer cancel()
		go reportConfigurationErrors(rt.settings.Watch(watch, time.Second))
	}
	if !cfg.MCPStdio {
		if host, _, err := net.SplitHostPort(cfg.Addr); err == nil && !isLocalHost(host) && rt.access == nil {
			return errors.New("an explicit access policy is required for non-loopback HTTP listeners")
		}
	}
	for _, definition := range rt.transports {
		stop, err := startTransport(transportContext, definition)
		if stop != nil {
			stopTransports = append(stopTransports, stop)
		}
		if err != nil {
			return err
		}
	}

	if cfg.MCPStdio {
		err := rt.MCP.Run(ctx, &mcp.StdioTransport{})
		if ctx.Err() != nil && errors.Is(err, context.Canceled) {
			return nil
		}
		return err
	}
	listener, err := net.Listen("tcp", cfg.Addr)
	if err != nil {
		return err
	}
	return rt.Serve(ctx, listener)
}

func reportConfigurationErrors(errors <-chan error) {
	var previous string
	for err := range errors {
		if message := err.Error(); message != previous {
			fmt.Fprintln(os.Stderr, message)
			previous = message
		}
	}
}

// Serve closes the listener on cancellation and allows in-flight requests
// up to ten seconds to finish before releasing application dependencies.
func (rt *Runtime) Serve(ctx context.Context, listener net.Listener) error {
	if rt.rejectedRoute.Load() {
		_ = listener.Close()
		return errReservedRoute
	}
	if err := rt.checkHTTPRouteLimits(); err != nil {
		_ = listener.Close()
		return err
	}
	if address, ok := listener.Addr().(*net.TCPAddr); ok && !address.IP.IsLoopback() && rt.access == nil {
		_ = listener.Close()
		return errors.New("an explicit access policy is required for non-loopback HTTP listeners")
	}
	active, cancelActive := context.WithCancel(context.WithoutCancel(ctx))
	defer cancelActive()
	server := &http.Server{Handler: rt, ReadHeaderTimeout: 5 * time.Second, IdleTimeout: time.Minute, BaseContext: func(net.Listener) context.Context { return active }}
	done := make(chan error, 1)
	go func() { done <- server.Serve(listener) }()
	select {
	case err := <-done:
		return err
	case <-ctx.Done():
		rt.draining.Store(true)
		shutdown, cancel := context.WithTimeout(context.Background(), rt.limits.DrainTimeout)
		defer cancel()
		if err := server.Shutdown(shutdown); err != nil {
			cancelActive()
			_ = server.Close()
			return err
		}
		if err := <-done; !errors.Is(err, http.ErrServerClosed) {
			return err
		}
		return nil
	}
}
