package cli

import (
	"slices"
	"strings"
	"testing"

	"github.com/techsavvyash/groot/internal/modelquery"
	"github.com/techsavvyash/groot/internal/project"
)

func TestTransportSelection(t *testing.T) {
	manifest := project.Default("shipping", "typescript")
	t.Setenv("GROOT_MCP_STDIO", "true")
	httpOnly := modelquery.Record{"hosts": []any{modelquery.Record{"transport": "http"}}}
	for _, example := range []struct {
		args             string
		http, mcp, stdio bool
	}{
		{"--transport=http", true, false, false},
		{"--transport=mcp", false, true, false},
		{"--transport=mcp --mcp-mode=stdio", false, true, true},
		{"--transport http,mcp --mcp-mode streamable-http", true, true, false},
		{"--mcp-mode stdio", false, true, true},
	} {
		t.Run(example.args, func(t *testing.T) {
			selection, err := parseLaunch(strings.Fields(example.args))
			if err != nil {
				t.Fatal(err)
			}
			if selection != (launchOptions{true, example.http, example.mcp, example.stdio}) {
				t.Fatalf("unexpected selection: %+v", selection)
			}
			if (selection.validateHosts(httpOnly) != nil) != example.mcp {
				t.Fatal("a flag cannot register an undeclared MCP transport")
			}
			got, err := selection.usesStdio(manifest)
			if err != nil || got != example.stdio {
				t.Fatalf("expected stdio=%t: %t %v", example.stdio, got, err)
			}
			if !example.stdio && !slices.Contains(selection.environment(manifest), "GROOT_MCP_STDIO=false") {
				t.Fatal("explicit mode did not override the environment")
			}
		})
	}
	implicit, err := parseLaunch(nil)
	if err != nil || implicit.selected {
		t.Fatal("no selection should preserve environment overrides")
	}
	if stdio, err := implicit.usesStdio(manifest); err != nil || !stdio {
		t.Fatal("environment selection was lost")
	}
	for _, invalid := range []string{"--transport grpc", "--transport=http,http", "--transport=", "--transport http --mcp-mode=stdio", "--transport=http,mcp --mcp-mode stdio", "--transport=mcp --transport=http", "--mcp-mode=bad"} {
		if _, err := parseLaunch(strings.Fields(invalid)); err == nil {
			t.Fatalf("accepted %s", invalid)
		}
	}
}
