package declarations

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func TestApplicationRecognizesExactHeimdallMust(t *testing.T) {
	repo, err := filepath.Abs("../../..")
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	t.Setenv("GOWORK", "off")
	put := func(name, content string) {
		t.Helper()
		file := filepath.Join(dir, name)
		if err := os.MkdirAll(filepath.Dir(file), 0755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(file, []byte(content), 0644); err != nil {
			t.Fatal(err)
		}
	}
	put("go.mod", fmt.Sprintf("module example.test/books\n\ngo 1.25.0\n\nrequire %s v0.0.0\n\nreplace %s => %q\n", runtimePath, runtimePath, filepath.Join(repo, "runtimes/go")))
	put("internal/bootstrap/transports.go", `package bootstrap
import (
	groot "`+runtimePath+`"
	"`+runtimePath+`/httpx"
	"`+runtimePath+`/mcpx"
)
var Transports = groot.Transports(httpx.Transport(), mcpx.Transport())
`)
	const applicationFile = "internal/bootstrap/application.go"
	const application = `package bootstrap
import (
	groot "` + runtimePath + `"
	"` + runtimePath + `/access"
	auth "` + runtimePath + `/access/heimdall"
	heimdall "github.com/techsavvyash/heimdall/sdk/go"
)
func sdkClient() *heimdall.Client { panic("inspection must not start the SDK") }
func Must(*access.Policy, error) *access.Policy { return nil }
var _ = auth.Must
%s
var Application = groot.Application{
	Name: "books", Modules: groot.Modules(), Transports: Transports, Access: %s,
}
`
	const trusted = "auth.Must(auth.New(sdkClient(), auth.Options{}))"
	put(applicationFile, fmt.Sprintf(application, "", trusted))
	cmd := exec.CommandContext(t.Context(), "go", "mod", "tidy")
	cmd.Dir = dir
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("go mod tidy: %v\n%s", err, out)
	}
	for _, tc := range []struct {
		name, variables, access, diagnostic string
		protected                           bool
	}{
		{name: "direct aliased import", access: trusted, protected: true},
		{name: "local alias", variables: "var policy = " + trusted + "\nvar alias = policy", access: "alias", protected: true},
		{name: "existing address", variables: "var policy access.Policy", access: "&policy", protected: true},
		{name: "explicit optional nil", access: "nil"},
		{name: "impersonator", access: "Must(nil, nil)", diagnostic: "explicit addressable value or heimdallaccess.Must"},
		{name: "nullable pointer", variables: "var policy *access.Policy", access: "policy", diagnostic: "explicit addressable value or heimdallaccess.Must"},
		{name: "local alias reassigned", variables: "var policy = " + trusted + "\nfunc later() { policy = nil }", access: "policy", diagnostic: "cannot be reassigned"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			put(applicationFile, fmt.Sprintf(application, tc.variables, tc.access))
			app, err := ReadApplication(dir)
			if tc.diagnostic != "" {
				if err == nil || !strings.Contains(err.Error(), tc.diagnostic) {
					t.Fatalf("expected %q, got %+v, %v", tc.diagnostic, app, err)
				}
				return
			}
			if err != nil || !app.Explicit || app.ProtectedAccess != tc.protected {
				t.Fatalf("unexpected application %+v, %v", app, err)
			}
		})
	}
}
