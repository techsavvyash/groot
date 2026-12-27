package heimdallmap

import (
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

func TestReadOnlyProjectsPublicSettings(t *testing.T) {
	for lang, dir := range map[string]string{"go": "internal/bootstrap", "typescript": "src/bootstrap"} {
		t.Run(lang, func(t *testing.T) {
			project := t.TempDir()
			if c, err := Read(project, lang); err != nil || !reflect.DeepEqual(c, Contract{}) {
				t.Fatalf("absent declaration: %#v %v", c, err)
			}
			root := filepath.Join(project, dir)
			if err := os.MkdirAll(root, 0700); err != nil {
				t.Fatal(err)
			}
			write := func(file, text string) {
				t.Helper()
				if err := os.WriteFile(filepath.Join(root, file), []byte(text), 0600); err != nil {
					t.Fatal(err)
				}
			}
			const config = "heimdall.transport.json"
			const perms = "heimdall.permissions.json"
			const settings = `{"sessionCookie":{"name":"__Host-books","origins":["https://private.test"]},"workspaceFromRequest":true,"mcpResource":{"resource":"https://books.test/mcp","authorizationServers":["https://identity.test/oauth"],"scopesSupported":["read"]}}`
			const permissions = `{"operation:books/view":"@public","operation:books/list":"public","operation:books/admin":"private.write","operation:books/enter":"@public"}`
			write(config, settings)
			write(perms, permissions)
			got, err := Read(project, lang)
			want := Contract{PublicOperations: []string{"operation:books/enter", "operation:books/view"}, CookieName: "__Host-books", ResourceMetadata: "https://books.test/.well-known/oauth-protected-resource/mcp"}
			if err != nil || !reflect.DeepEqual(got, want) {
				t.Fatalf("contract %#v %v", got, err)
			}
			reject := func() {
				t.Helper()
				if c, err := Read(project, lang); err == nil || strings.Contains(err.Error(), "private") || !reflect.DeepEqual(c, Contract{}) {
					t.Fatalf("failed to reject or redact %#v %v", c, err)
				}
			}
			for _, bad := range []string{"null", "", `{"private":true}`, `{"workspaceFromRequest":null}`, `{"WorkspaceFromRequest":true}`, `{"workspaceFromRequest":true,"workspaceFromRequest":false}`, `{"sessionCookie":{"name":"cookie","origins":["*"]}}`, `{"mcpResource":{"resource":"https://book.test/mcp","authorizationServers":["https://auth.test"],"scopesSupported":null}}`, `{"sessionCookie":{"name":"a","name":"b","origins":["https://private.test"]}}`} {
				write(config, bad)
				reject()
			}
			write(config, settings)
			for _, bad := range []string{"null", "", `{"private":"@public"}`, `{"operation:books/a":"@public","operation:books/a":"private"}`, `{"operation:books/a":null}`} {
				write(perms, bad)
				reject()
			}
			write(perms, permissions)
			for _, file := range []string{config, perms} {
				path := filepath.Join(root, file)
				if err := os.Rename(path, path+".actual"); err != nil {
					t.Fatal(err)
				}
				if err := os.Symlink(file+".actual", path); err != nil {
					t.Skip(err)
				}
				reject()
				if err := os.Rename(path+".actual", path); err != nil {
					t.Fatal(err)
				}
			}
		})
	}
}
