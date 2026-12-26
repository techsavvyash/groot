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
