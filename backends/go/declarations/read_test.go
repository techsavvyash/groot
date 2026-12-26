package declarations

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func TestReadProviderErrors(t *testing.T) {
	root, err := filepath.Abs("../../..")
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	t.Setenv("GOWORK", "off")
	write := func(name, content string) {
		t.Helper()
		path := filepath.Join(dir, name)
		if err := os.MkdirAll(filepath.Dir(path), 0755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(content), 0644); err != nil {
			t.Fatal(err)
		}
	}
	write("go.mod", fmt.Sprintf("module example.com/shop\n\ngo 1.25.0\n\nrequire %s v0.0.0\n\nreplace %s => %q\n", runtimePath, runtimePath, filepath.Join(root, "runtimes/go")))
	write("internal/payments/module.go", `package payments
import groot "`+runtimePath+`"
var Module = groot.Module{Name: "payments", Services: Services}
`)
	write("internal/payments/ports/inbound/ports.go", `package inbound
type Creator interface { Create() }
type Refunder interface { Refund() }
`)
	write("internal/payments/app/provider.go", `package app
type Service struct{}
func NewService() *Service { panic("constructor must not run during inspection") }
func (*Service) Create() {}
type Alternate struct{}
func NewAlternate() *Alternate { panic("constructor must not run during inspection") }
func (*Alternate) Create() {}
`)
	const declarations = `package payments
import (
	groot "` + runtimePath + `"
	"example.com/shop/internal/payments/app"
	"example.com/shop/internal/payments/ports/inbound"
)
var Services = groot.Services(
	%s,
)
`
	const valid = "groot.Provide(app.NewService).As(groot.Port[inbound.Creator]())"
	const servicesFile = "internal/payments/services.go"
	write(servicesFile, fmt.Sprintf(declarations, valid))
	cmd := exec.CommandContext(t.Context(), "go", "mod", "tidy")
	cmd.Dir = dir
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("go mod tidy: %v\n%s", err, out)
	}
	modules, err := Read(dir)
	if err != nil {
		t.Fatal(err)
	}
	if len(modules) != 1 || len(modules[0].Providers) != 1 {
		t.Fatalf("expected one module with a provider, got %+v", modules)
	}

	for _, tc := range []struct{ name, providers, message string }{
		{"incompatible implementation", "groot.Provide(app.NewService).As(groot.Port[inbound.Refunder]())", "does not implement"},
		{"duplicate provider", valid + ",\n\t" + valid, "duplicate provider"},
		{"duplicate port", valid + ",\n\tgroot.Provide(app.NewAlternate).As(groot.Port[inbound.Creator]())", "duplicate port"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			write(servicesFile, fmt.Sprintf(declarations, tc.providers))
			_, err := Read(dir)
			if err == nil || !strings.Contains(err.Error(), servicesFile+":") || !strings.Contains(err.Error(), tc.message) {
				t.Fatalf("expected %q at %s, got %v", tc.message, servicesFile, err)
			}
		})
	}
}
