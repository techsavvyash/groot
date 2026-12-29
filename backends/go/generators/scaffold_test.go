package scaffold

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/techsavvyash/groot/backends/go/analysis"
)

func must(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

func TestRuntimeDir(t *testing.T) {
	root, err := filepath.Abs("../../..")
	must(t, err)
	for _, local := range []string{"", root} {
		dir, err := runtimeDir(local)
		must(t, err)
		if dir != filepath.Join(root, "runtimes", "go") {
			t.Fatalf("resolved %q to %q", local, dir)
		}
	}
	if _, err := runtimeDir(t.TempDir()); err == nil {
		t.Fatal("accepted a checkout without runtimes/go")
	}
}

func TestStarter(t *testing.T) {
	if testing.Short() {
		t.Skip("runs Wire and builds a fresh module")
	}
	root, err := filepath.Abs("../../..")
	must(t, err)
	t.Chdir(t.TempDir())
	t.Setenv("GOWORK", "off")
	must(t, New("shipping", "", root))
	t.Chdir("shipping")
	run := func(args ...string) {
		t.Helper()
		if output, err := exec.Command("go", args...).CombinedOutput(); err != nil {
			t.Fatalf("go %s: %v\n%s", strings.Join(args, " "), err, output)
		}
	}
	run("build", "./cmd/service")
	must(t, Generate("service", "shipping/quote"))
	must(t, Injector(".", false))
	for _, kind := range []string{"http", "mcp"} {
		must(t, Generate(kind, "shipping/quote"))
	}
	const servicesPath = "internal/shipping/services.go"
	const modulePath = "internal/shipping/module.go"
	services, err := os.ReadFile(servicesPath)
	must(t, err)
	mod, err := os.ReadFile(modulePath)
	must(t, err)
	must(t, write("internal/shipping/ports/inbound/alternate.go", `package inbound
import "context"
type Alternate interface { Execute(context.Context, string) (string, error) }
`))
	edited := strings.Replace(string(services), "groot.Port[inbound.Quote]()", "groot.Port[inbound.Quote](), groot.Port[inbound.Alternate]()", 1)
	edited = strings.Replace(edited, "Alternate]()),", "Alternate]()) /* shared service */,", 1)
	edited += "\n// Custom comment stays in place.\nvar custom    =    42\n"
	must(t, os.WriteFile(servicesPath, []byte(edited), 0644))
	must(t, Generate("service", "shipping/status"))
	updated, err := os.ReadFile(servicesPath)
	must(t, err)
	newEntry := "\tgroot.Provide(app.NewStatus).As(groot.Port[inbound.Status]()),\n"
	if strings.Replace(string(updated), newEntry, "", 1) != edited {
		t.Fatalf("service scaffold changed existing declarations\n%s", updated)
	}
	updated, err = os.ReadFile(modulePath)
	must(t, err)
	if string(updated) != string(mod) {
		t.Fatalf("service scaffold changed the module entry point\n%s", updated)
	}
	must(t, Generate("http", "shipping/alternate"))
	must(t, Generate("mcp", "shipping/status"))
	must(t, write("internal/shipping/providers_legacy.go", `package feature
import (
	"github.com/goforj/wire"
	"example.com/shipping/internal/shipping/app"
	"example.com/shipping/internal/shipping/ports/inbound"
)
var LegacyProviders = wire.NewSet(app.NewLegacy, wire.Bind(new(inbound.Legacy), new(*app.Legacy)))
`))
	for _, file := range service {
		must(t, write("internal/shipping/"+strings.ReplaceAll(file.path, "SLUG", "legacy"), strings.ReplaceAll(file.body, "ACTION", "Legacy")))
	}
	must(t, Generate("mcp", "shipping/legacy"))
	if err := Injector(".", false); err == nil {
		t.Fatal("expected stale injector")
	}
	must(t, Injector(".", true))
	must(t, Injector(".", false))
	injector, err := os.ReadFile("cmd/service/wire.go")
	must(t, err)
	if strings.Count(string(injector), ".NewQuote,") != 1 ||
		!strings.Contains(string(injector), "new(shippingInbound.Quote)") ||
		!strings.Contains(string(injector), "new(shippingInbound.Alternate)") {
		t.Fatalf("expected one constructor and both port bindings\n%s", injector)
	}
	run("tool", "wire", "gen", "-generate_command=go tool wire", "./cmd/service")
	data, err := os.ReadFile("cmd/service/wire_gen.go")
	must(t, err)
	combined, _, _ := strings.Cut(string(data), "func buildHTTP")
	if strings.Count(combined, ".NewQuote()") != 1 ||
		!strings.Contains(string(data), "RegisterQuote(rt.HTTP, shippingQuote)") ||
		!strings.Contains(string(data), "RegisterQuote(rt.MCP, shippingQuote)") ||
		!strings.Contains(string(data), "RegisterAlternate(rt.HTTP, shippingAlternate)") ||
		!strings.Contains(string(data), "assemble(cfg, quote, legacy, quote, status)") {
		t.Fatalf("expected a shared service across ports and transports, alongside the legacy provider\n%s", data)
	}
	run("test", "./...")
	got, err := check.Scan(".")
	must(t, err)
	if len(got) != 0 {
		t.Fatal(got)
	}
	must(t, write("internal/shipping/app/leak.go", "package app\nimport _ \"net/http\""))
	got, err = check.Scan(".")
	must(t, err)
	if len(got) != 1 || got[0].File != "internal/shipping/app/leak.go" {
		t.Fatal(got)
	}
}

func TestPreserveUserFiles(t *testing.T) {
	t.Chdir(t.TempDir())
	const injector = "package main\n"
	must(t, write("cmd/service/wire.go", injector))
	must(t, Injector(".", true))
	data, err := os.ReadFile("cmd/service/wire.go")
	must(t, err)
	if string(data) != injector {
		t.Fatal("overwrote a handwritten injector")
	}

	must(t, write("go.mod", "module example.com/shop\n"))
	const existing = "package app\n"
	must(t, write("internal/items/app/quote.go", existing))
	if err := Generate("service", "items/quote"); err == nil {
		t.Fatal("should reject a conflicting file")
	}
	data, err = os.ReadFile("internal/items/app/quote.go")
	must(t, err)
	if string(data) != existing {
		t.Fatal("overwrote existing service")
	}
	if _, err := os.Stat("internal/items/ports/inbound/quote.go"); !os.IsNotExist(err) {
		t.Fatal("partial scaffold after conflict")
	}
}

func TestInvalidTargets(t *testing.T) {
	t.Chdir(t.TempDir())
	must(t, write("go.mod", "module example.com/shop\n"))
	for _, target := range []string{"items", "../bad", "items/../bad", "items//bad", "items/quote.go", "/"} {
		if err := Generate("service", target); err == nil {
			t.Errorf("accepted %q", target)
		}
	}
	if err := Generate("mcp", "items/quote"); err == nil {
		t.Fatal("missing service")
	}
}
