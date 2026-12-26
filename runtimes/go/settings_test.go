package groot_test

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/danielgtaylor/huma/v2"
	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/techsavvyash/groot/runtimes/go"
	"github.com/techsavvyash/groot/runtimes/go/config"
)

func TestConfiguredRunValidatesBeforeBuild(t *testing.T) {
	t.Chdir(t.TempDir())
	t.Setenv("GROOT_ENV", "production")
	t.Setenv("GROOT_DATABASE__DSN", "")
	dsn := config.Secret("dsn", config.Required())
	err := groot.RunConfigured(func(groot.Config) (*groot.Runtime, func(), error) {
		t.Fatal("builder ran with invalid configuration")
		return nil, nil, nil
	}, config.Group("database", dsn))
	if err == nil || !strings.Contains(err.Error(), "database.dsn") {
		t.Fatalf("expected startup configuration diagnostic, got %v", err)
	}
}

func TestHostProfilesFromManifestAndEnvironment(t *testing.T) {
	t.Chdir(t.TempDir())
	t.Setenv("GROOT_ENV", "production")
	t.Setenv("GROOT_ADDR", "invalid")
	t.Setenv("GROOT_MCP_STDIO", "false")
	for _, key := range []string{"GROOT_HTTP_ENABLED", "GROOT_MCP_ENABLED"} {
		t.Setenv(key, "true")
		if err := os.Unsetenv(key); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile("groot.yaml", []byte("name: profile\ntransports:\n  http:\n    enabled: false\n  mcp:\n    enabled: false\nconfig:\n  directory: deployment\n"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir("deployment", 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile("deployment/default.yaml", []byte("profile: {count: 42}\n"), 0600); err != nil {
		t.Fatal(err)
	}
	count := config.Int("count")
	schema := config.Group("profile", count)
	run := func(wantHTTP bool) {
		t.Helper()
		err := groot.RunConfigured(func(cfg groot.Config) (*groot.Runtime, func(), error) {
			if cfg.DisableHTTP == wantHTTP || !cfg.DisableMCP || count.Get(groot.Settings(cfg)) != 42 {
				t.Fatal("incorrect manifest or environment profile")
			}
			rt, err := groot.New(cfg)
			if err != nil {
				t.Fatal(err)
			}
			huma.Get(rt.HTTP, "/profile", func(context.Context, *struct{}) (*struct{}, error) {
				return &struct{}{}, nil
			})
			want := 404
			if wantHTTP {
				want = 204
			}
			for _, check := range []struct {
				path string
				code int
			}{{"/profile", want}, {"/mcp", 404}, {"/healthz", 200}} {
				w := httptest.NewRecorder()
				rt.ServeHTTP(w, httptest.NewRequest("GET", check.path, nil))
				if w.Code != check.code {
					t.Errorf("GET %s: got %d, want %d", check.path, w.Code, check.code)
				}
			}
			return rt, nil, nil
		}, schema)
		if err == nil || !strings.Contains(err.Error(), "listen") {
			t.Fatalf("expected reserved invalid listen address, got %v", err)
		}
	}
	run(false)
	t.Setenv("GROOT_HTTP_ENABLED", "true")
	run(true)
}

func TestConfiguredRequestsPinHTTPAndMCP(t *testing.T) {
	t.Chdir(t.TempDir())
	t.Setenv("GROOT_ENV", "production")
	t.Setenv("GROOT_APP__COUNT", "1")
	count := config.Int("count", config.Default(0), config.Reloadable())
	cfg, err := groot.Configure(groot.Config{}, config.Group("app", count))
	if err != nil {
		t.Fatal(err)
	}
	rt, err := groot.New(cfg)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	type reads struct {
		Before int `json:"before"`
		After  int `json:"after"`
	}
	started := make(chan string, 2)
	release := make(chan struct{})
	operation := func(ctx context.Context, kind string) (reads, error) {
		first, ok := config.FromContext(ctx)
		if !ok {
			return reads{}, fmt.Errorf("%s context has no config snapshot", kind)
		}
		select {
		case started <- kind:
		case <-ctx.Done():
			return reads{}, ctx.Err()
		}
		select {
		case <-release:
		case <-ctx.Done():
			return reads{}, ctx.Err()
		}
		last, _ := config.FromContext(ctx)
		return reads{count.Get(first), count.Get(last)}, nil
	}
	huma.Get(rt.HTTP, "/test", func(ctx context.Context, _ *struct{}) (*struct{ Body reads }, error) {
		result, err := operation(ctx, "HTTP")
		return &struct{ Body reads }{result}, err
	})
	mcp.AddTool(rt.MCP, &mcp.Tool{Name: "counter"}, func(ctx context.Context, _ *mcp.CallToolRequest, _ struct{}) (*mcp.CallToolResult, reads, error) {
		value, err := operation(ctx, "MCP")
		return nil, value, err
	})
	server := httptest.NewServer(rt)
	defer server.Close()
	client := mcp.NewClient(&mcp.Implementation{Name: "test", Version: "1"}, nil)
	session, err := client.Connect(ctx, &mcp.StreamableClientTransport{Endpoint: server.URL + "/mcp"}, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer session.Close()

	httpDone := make(chan error, 1)
	mcpDone := make(chan error, 1)
	go func() {
		req, _ := http.NewRequestWithContext(ctx, "GET", server.URL+"/test", nil)
		response, err := server.Client().Do(req)
		if err != nil {
			httpDone <- err
			return
		}
		defer response.Body.Close()
		var result reads
		if err := json.NewDecoder(response.Body).Decode(&result); err != nil || result != (reads{1, 1}) {
			httpDone <- fmt.Errorf("HTTP operation lost pinned values: %+v %v", result, err)
			return
		}
		httpDone <- nil
	}()
	go func() {
		response, err := session.CallTool(ctx, &mcp.CallToolParams{Name: "counter"})
		if err != nil {
			mcpDone <- err
			return
		}
		result, _ := json.Marshal(response.StructuredContent)
		if response.IsError || string(result) != "{\"after\":1,\"before\":1}" {
			mcpDone <- fmt.Errorf("MCP operation lost pinned values: %s", result)
			return
		}
		mcpDone <- nil
	}()
	for range 2 {
		select {
		case <-started:
		case <-ctx.Done():
			t.Fatal("operations did not start")
		}
	}
	t.Setenv("GROOT_APP__COUNT", "2")
	if err := rt.ReloadConfig(ctx); err != nil {
		t.Fatal(err)
	}
	close(release)
	for _, done := range []<-chan error{httpDone, mcpDone} {
		if err := <-done; err != nil {
			t.Error(err)
		}
	}
	w := httptest.NewRecorder()
	rt.ServeHTTP(w, httptest.NewRequest("GET", "/test", nil))
	if !strings.Contains(w.Body.String(), "{\"before\":2,\"after\":2}") {
		t.Errorf("new operation received stale snapshot: %s", w.Body.String())
	}
}
