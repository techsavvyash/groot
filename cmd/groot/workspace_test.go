package main

import (
	"os"
	"path/filepath"
	"testing"
)

func TestWorkspaceForNestedPinnedService(t *testing.T) {
	for _, tc := range []struct {
		name                  string
		module, pinned, local bool
		selected, want        string
	}{
		{"pinned", true, true, false, "", "off"},
		{"explicit", true, true, false, "/opt/other/go.work", "/opt/other/go.work"},
		{"local", true, true, true, "", ""},
		{"framework development", true, false, false, "", ""},
		{"typescript", false, true, false, "", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Chdir(t.TempDir())
			t.Setenv("GOWORK", tc.selected)
			for path, create := range map[string]bool{
				"groot.yaml": true, "go.mod": tc.module,
				".groot/runtime/manifest.json": tc.pinned, "go.work": tc.local,
			} {
				if create {
					if err := os.MkdirAll(filepath.Dir(path), 0755); err != nil {
						t.Fatal(err)
					}
					if err := os.WriteFile(path, nil, 0644); err != nil {
						t.Fatal(err)
					}
				}
			}
			if err := configureWorkspace(); err != nil {
				t.Fatal(err)
			}
			if got := os.Getenv("GOWORK"); got != tc.want {
				t.Fatalf("GOWORK = %q, want %q", got, tc.want)
			}
		})
	}
}
