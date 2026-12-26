// Package groot hosts Huma and MCP on one HTTP listener, or MCP over stdio.
// Application dependencies are supplied by a generated constructor at startup.
package groot

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"os"
	"os/signal"
	"strconv"
	"syscall"
	"time"

	"github.com/danielgtaylor/huma/v2"
	"github.com/danielgtaylor/huma/v2/adapters/humago"
	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/techsavvyash/groot/runtimes/go/config"
	"github.com/techsavvyash/groot/runtimes/go/fault"
	"github.com/techsavvyash/groot/runtimes/go/httpx"
	"github.com/techsavvyash/groot/runtimes/go/mcpx"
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
	DisableHTTP bool
	DisableMCP  bool

	startup          context.Context
	settings         *config.Store
	configDirectory  string
	nameFromManifest string
}

type Runtime struct {
	HTTP     huma.API
	MCP      *mcp.Server
	mux      *http.ServeMux
	faults   *fault.Registry
	settings *config.Store
}

func New(config Config, catalogs ...fault.Catalog) (*Runtime, error) {
	registry, err := fault.New(catalogs...)
	if err != nil {
		return nil, err
	}
	if config.Name == "" {
		config.Name = "Groot"
	}
	httpx.Install()
	mux := http.NewServeMux()
	cfg := huma.DefaultConfig(config.Name, "1.0.0")
	// Keep the wire representation identical to the Go DTO. Huma's default
	// hook otherwise inserts a $schema property in JSON responses.
	cfg.CreateHooks = nil
	cfg.SchemasPath = ""
	cfg.OpenAPI.OpenAPI = "3.1.1"
	if config.DisableDocs || config.DisableHTTP {
		cfg.DocsPath = ""
		cfg.OpenAPIPath = ""
	}
	httpMux := mux
	if config.DisableHTTP {
		httpMux = http.NewServeMux()
	}
	api := humago.New(httpMux, cfg)
	server := mcp.NewServer(&mcp.Implementation{Name: config.Name, Version: cfg.Info.Version}, nil)
	if config.settings != nil {
		server.AddReceivingMiddleware(func(next mcp.MethodHandler) mcp.MethodHandler {
			return func(ctx context.Context, method string, request mcp.Request) (mcp.Result, error) {
				return next(config.settings.Pin(ctx), method, request)
			}
		})
	}
	server.AddReceivingMiddleware(mcpx.Guard(registry))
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
	return &Runtime{HTTP: api, MCP: server, mux: mux, faults: registry, settings: config.settings}, nil
}

func (rt *Runtime) ServeHTTP(w http.ResponseWriter, r *http.Request) {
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
	if cfg.Addr == "" {
		cfg.Addr = "127.0.0.1:8080"
	}
	rt, cleanup, err := build(cfg)
	if cleanup != nil {
		defer cleanup()
	}
	if err != nil {
		return err
	}
	if rt == nil {
		return errors.New("application builder returned no runtime")
	}
	if ctx.Err() != nil {
		return nil
	}
	if rt.settings != nil {
		watch, cancel := context.WithCancel(ctx)
		defer cancel()
		go reportConfigurationErrors(rt.settings.Watch(watch, time.Second))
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

func environmentBool(name string, fallback bool) (bool, error) {
	raw, ok := os.LookupEnv(name)
	if !ok {
		return fallback, nil
	}
	value, err := strconv.ParseBool(raw)
	if err != nil {
		return false, fmt.Errorf("%s must be a boolean (true or false)", name)
	}
	return value, nil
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
	server := &http.Server{Handler: rt, ReadHeaderTimeout: 5 * time.Second, IdleTimeout: time.Minute}
	done := make(chan error, 1)
	go func() { done <- server.Serve(listener) }()
	select {
	case err := <-done:
		return err
	case <-ctx.Done():
		shutdown, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		if err := server.Shutdown(shutdown); err != nil {
			_ = server.Close()
			return err
		}
		if err := <-done; !errors.Is(err, http.ErrServerClosed) {
			return err
		}
		return nil
	}
}
