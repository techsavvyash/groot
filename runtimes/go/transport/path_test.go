package transport

import "testing"

func TestReservedPath(t *testing.T) {
	for _, path := range []string{"/healthz", "/readyz/", "/openapi.json/sub", "/docs/foo", "/mcp", "/%6dcp", "/%256dcp%2ffoo", "/public/../docs"} {
		if !ReservedPath(path) {
			t.Errorf("expected reserved path %q", path)
		}
	}
	for _, path := range []string{"/docs-site", "/mcp-tools", "/v1/{id}", "/v1/mcp", "/healthy"} {
		if ReservedPath(path) {
			t.Errorf("unexpected reserved path %q", path)
		}
	}
}
