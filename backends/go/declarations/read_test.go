package declarations

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/techsavvyash/groot/backends/go/source"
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

func TestCandidateConfigPreservesCancellation(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	reader := SourceReader{Loader: source.NewLoader(ctx)}
	_, err := reader.loadCandidateConfig(t.TempDir(), configGroupRef{pkg: "example.test/settings", name: "Config"})
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("expected cancellation, got %v", err)
	}
}

func TestReadFamilyWithImportedConfiguration(t *testing.T) {
	root, err := filepath.Abs("../../..")
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	t.Setenv("GOWORK", "off")
	const module = "example.com/shop"
	const adapter = module + "/internal/payments/adapters/outbound/store"
	const settings = module + "/internal/payments/settings"
	const ports = module + "/internal/payments/ports/outbound"
	for name, content := range map[string]string{
		"go.mod": fmt.Sprintf("module %s\n\ngo 1.25.0\n\nrequire %s v0.0.0\n\nreplace %s => %q\n", module, runtimePath, runtimePath, filepath.Join(root, "runtimes/go")),
		"internal/payments/module.go": `package payments
import (
	groot "` + runtimePath + `"
	"` + adapter + `"
	"` + ports + `"
)
var Module = groot.Module{Name: "payments", Families: []groot.ProviderFamily{
	groot.Family("repository").As(groot.Port[outbound.Repository]()).
		Providers(groot.Provide(store.NewMemory).Named("memory"),
			groot.Provide(store.NewPostgres).Named("postgres").Config(store.Config)).
		Select(Choice),
}}
`,
		"internal/payments/config.go": `package payments
import (
	c "` + configPackage + `"
	"` + settings + `"
)
var Choice = c.Provider[any]("repository.provider", c.Values("memory", "postgres"), c.Default("memory"))
var Config = c.Group("payments", Choice, c.Group("limits", settings.Limit))
`,
		"internal/payments/settings/limits.go": `package settings
import c "` + configPackage + `"
var Limit = c.Int("daily", c.Default(3))
`,
		"internal/payments/ports/outbound/store.go": "package outbound\ntype Repository interface{ Save() }\n",
		"internal/payments/adapters/outbound/store/store.go": `package store
import c "` + configPackage + `"
type Memory struct{}
func (*Memory) Save() {}
func NewMemory() *Memory { panic("must not execute") }
type Postgres struct{}
func (*Postgres) Save() {}
func NewPostgres() *Postgres { panic("must not execute") }
var Config = c.Group("payments", c.Secret("postgres.dsn", c.Required()))
`,
	} {
		file := filepath.Join(dir, name)
		if err := os.MkdirAll(filepath.Dir(file), 0755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(file, []byte(content), 0644); err != nil {
			t.Fatal(err)
		}
	}
	cmd := exec.CommandContext(t.Context(), "go", "mod", "tidy")
	cmd.Dir = dir
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("go mod tidy: %v\n%s", err, out)
	}
	reader := SourceReader{Loader: source.NewLoader(t.Context())}
	modules, err := reader.Read(dir)
	if err != nil {
		t.Fatal(err)
	}
	const selector = "payments.repository.provider"
	if len(modules) != 1 || len(modules[0].Families) != 1 || modules[0].Families[0].SelectorKey != selector {
		t.Fatalf("expected statically resolved family, got %+v", modules)
	}
	defs, bindings, err := reader.ReadConfigBindings(dir)
	if err != nil {
		t.Fatal(err)
	}
	if key := bindings[ConfigBinding{Package: settings, Name: "Limit"}]; key != "payments.limits.daily" {
		t.Fatalf("expected imported key binding, got %q", key)
	}
	if len(defs) != 3 || defs[1].Key != "payments.postgres.dsn" || defs[1].When == nil ||
		defs[1].When.Key != selector || defs[1].When.Equals != "postgres" {
		t.Fatalf("expected conditional candidate configuration, got %+v", defs)
	}
}
