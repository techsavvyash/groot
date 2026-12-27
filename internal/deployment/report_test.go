package deployment

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/techsavvyash/groot/internal/modelquery"
	"github.com/techsavvyash/groot/internal/project"
	"github.com/techsavvyash/groot/runtimes/go/config"
)

func TestBuildResolvesStartupRoutesAndRedactsSecrets(t *testing.T) {
	dir := t.TempDir()
	if err := os.Mkdir(filepath.Join(dir, "config"), 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "config", "production.yaml"), []byte("shop.prefix: /api\n"), 0644); err != nil {
		t.Fatal(err)
	}
	t.Setenv("GROOT_SHOP__TOKEN", "private-canary")
	row := modelquery.Record{
		"configuration": []config.Definition{{Key: "shop.prefix", Type: "string", Lifecycle: "startup"}, {Key: "shop.token", Type: "string", Sensitive: true, Lifecycle: "startup"}},
		"hosts":         []any{modelquery.Record{"id": "host:http", "transport": "http", "enabled": true}},
		"routes": []any{modelquery.Record{
			"id": "route:shop/get", "hostId": "host:http", "operationId": "operation:shop/get", "method": "GET",
			"path": modelquery.Record{"kind": "concat", "parts": []any{
				modelquery.Record{"kind": "config", "key": "shop.prefix"},
				modelquery.Record{"kind": "literal", "value": "/things/{thing}"},
			}},
		}},
	}
	manifest := project.Default("shop", "go")
	manifest.Transports.MCP.Enabled = false
	report, err := Build(dir, "production", manifest, row)
	if err != nil || len(report.Routes) != 1 || report.Routes[0].Path != "/api/things/{thing}" {
		t.Fatalf("report: %+v, %v", report, err)
	}
	if got := report.Configuration[1].Value; got != config.Redacted {
		t.Fatalf("secret was not redacted")
	}
	row["routes"] = append(row["routes"].([]any), modelquery.Record{
		"id": "route:shop/duplicate", "hostId": "host:http", "operationId": "operation:shop/get", "method": "GET",
		"path": modelquery.Record{"kind": "literal", "value": "/api/things/{item}"},
	})
	if _, err := Build(dir, "production", manifest, row); err == nil || !strings.Contains(err.Error(), "collision") {
		t.Fatalf("colliding deployment paths: %v", err)
	}
}

func TestDeploymentIsRestrictedToRegisteredTransports(t *testing.T) {
	dir := t.TempDir()
	row := modelquery.Record{
		"configuration": []config.Definition{},
		"hosts": []any{
			modelquery.Record{"id": "host:http", "transport": "http", "enabled": true},
			modelquery.Record{"id": "host:mcp", "transport": "mcp", "enabled": true},
		},
		"routes": []any{modelquery.Record{"id": "route:shop/get", "hostId": "host:http", "method": "GET", "path": modelquery.Record{"kind": "literal", "value": "/get"}}},
		"tools":  []any{modelquery.Record{"id": "tool:shop/get", "hostId": "host:mcp", "name": modelquery.Record{"kind": "literal", "value": "shop_get"}}},
	}
	manifest := project.Default("shop", "go")
	t.Setenv("GROOT_HTTP_ENABLED", "TRUE")
	t.Setenv("GROOT_MCP_ENABLED", "1")
	t.Setenv("GROOT_MCP_STDIO", "t")
	report, err := Build(dir, "test", manifest, row)
	if err != nil || len(report.Routes) != 0 || report.Hosts[0].Enabled || len(report.Tools) != 1 {
		t.Fatalf("unexpected stdio profile: %+v, %v", report, err)
	}
	t.Setenv("GROOT_MCP_ENABLED", "false")
	if _, err := Build(dir, "test", manifest, row); err == nil {
		t.Fatal("accepted stdio with MCP disabled")
	}
	t.Setenv("GROOT_MCP_ENABLED", "true")
	row["hosts"] = row["hosts"].([]any)[:1]
	if _, err := Build(dir, "test", manifest, row); err == nil {
		t.Fatal("invented a missing MCP host")
	}
	t.Setenv("GROOT_MCP_STDIO", "0")
	t.Setenv("GROOT_MCP_TRANSPORT", "stdio")
	if _, err := Build(dir, "test", manifest, row); err == nil || !strings.Contains(err.Error(), "enables mcp") {
		t.Fatalf("accepted deployment with an undeclared MCP host: %v", err)
	}
	t.Setenv("GROOT_MCP_ENABLED", "false")
	report, err = Build(dir, "test", manifest, row)
	if err != nil || len(report.Routes) != 1 || len(report.Tools) != 0 {
		t.Fatalf("explicit flag must win without adding an absent host: %+v, %v", report, err)
	}
}

func TestDeploymentRejectsBlockedPathsAndUndeclaredHTTP(t *testing.T) {
	t.Setenv("GROOT_MCP_STDIO", "false")
	t.Setenv("GROOT_HTTP_ENABLED", "true")
	t.Setenv("GROOT_MCP_ENABLED", "false")
	model := modelquery.Record{"configuration": []config.Definition{}, "hosts": []any{}}
	manifest := project.Default("shop", "typescript")
	if _, err := Build(t.TempDir(), "test", manifest, model); err == nil || !strings.Contains(err.Error(), "enables http") {
		t.Fatalf("accepted undeclared HTTP host: %v", err)
	}
	model["hosts"] = []any{modelquery.Record{"id": "host:http", "transport": "http"}}
	model["configuration"] = []config.Definition{{Key: "shop.route", Type: "string", Lifecycle: "startup"}}
	model["routes"] = []any{modelquery.Record{
		"id": "route:shop/send", "hostId": "host:http", "method": "POST", "path": modelquery.Record{"kind": "config", "key": "shop.route"},
	}}
	for _, path := range []string{"/mcp", "/%6dcp/messages", "/docs/tools", "/healthz", "/readyz", "/openapi.json"} {
		t.Setenv("GROOT_SHOP__ROUTE", path)
		if _, err := Build(t.TempDir(), "test", manifest, model); err == nil || !strings.Contains(err.Error(), "invalid route path") {
			t.Errorf("reserved %s, got %v", path, err)
		}
	}
	t.Setenv("GROOT_SHOP__ROUTE", "/docs-export")
	if _, err := Build(t.TempDir(), "test", manifest, model); err != nil {
		t.Fatal(err)
	}
}
