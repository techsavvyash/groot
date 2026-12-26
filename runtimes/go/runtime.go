// Package groot hosts Huma and MCP on one HTTP listener, or MCP over stdio.
// Application dependencies are supplied by a generated constructor at startup.
package groot

import (
	"context"
	"errors"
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
}

type Runtime struct {
	HTTP   huma.API
	MCP    *mcp.Server
	mux    *http.ServeMux
	faults *fault.Registry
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
	if config.DisableDocs {
		cfg.DocsPath = ""
		cfg.OpenAPIPath = ""
	}
	api := humago.New(mux, cfg)
	server := mcp.NewServer(&mcp.Implementation{Name: config.Name, Version: cfg.Info.Version}, nil)
	server.AddReceivingMiddleware(mcpx.Guard(registry))
	mux.Handle("/mcp", mcp.NewStreamableHTTPHandler(
		func(*http.Request) *mcp.Server { return server },
		&mcp.StreamableHTTPOptions{Stateless: true, JSONResponse: true},
	))
	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"status":"ok"}`))
	})
	return &Runtime{HTTP: api, MCP: server, mux: mux, faults: registry}, nil
}

func (rt *Runtime) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	rt.mux.ServeHTTP(w, r.WithContext(rt.faults.WithContext(r.Context())))
}

// Run builds the graph once, serves requests until shutdown, then runs the
// generated cleanup. Set GROOT_MCP_STDIO=true to skip the HTTP listener.
func Run(build func(Config) (*Runtime, func(), error)) error {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	cfg := Config{
		Name:        os.Getenv("GROOT_NAME"),
		Addr:        os.Getenv("GROOT_ADDR"),
		DisableDocs: os.Getenv("GROOT_ENV") == "production",
	}
	if raw, ok := os.LookupEnv("GROOT_MCP_STDIO"); ok {
		enabled, err := strconv.ParseBool(raw)
		if err != nil {
			return errors.New("GROOT_MCP_STDIO must be a boolean (true or false)")
		}
		cfg.MCPStdio = enabled
	}
	if cfg.Addr == "" {
		cfg.Addr = "127.0.0.1:8080"
	}
	rt, cleanup, err := build(cfg)
	if err != nil {
		return err
	}
	if cleanup != nil {
		defer cleanup()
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
