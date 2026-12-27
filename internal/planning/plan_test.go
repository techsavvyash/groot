package planning

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/techsavvyash/groot/internal/ir"
	"github.com/techsavvyash/groot/internal/project"
)

type testRunner struct{}

type replayRunner struct {
	testRunner
	inspections, checks int
}

func (runner *replayRunner) Inspect(string) (ir.Application, error) {
	runner.inspections++
	return ir.Application{Version: ir.Version, Language: "typescript", Modules: []ir.Module{}}, nil
}

func (runner *replayRunner) Exists(dir string, _ Step) (bool, error) {
	_, err := os.Stat(filepath.Join(dir, "src/modules/invoices/adapters/outbound/postgres.ts"))
	return err == nil, err
}

func (runner *replayRunner) ValidateIntent(_ string, steps []Step) (string, error) {
	if len(steps) > 0 {
		runner.checks++
	}
	return "unchanged", nil
}

func TestReplayReadsInstalledDriverOnceWithoutNPM(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("PATH", t.TempDir()) // any attempt to launch npm would fail
	if err := os.MkdirAll(filepath.Join(dir, "node_modules/@groot/typescript-storage"), 0755); err != nil {
		t.Fatal(err)
	}
	adapter := filepath.Join(dir, "src/modules/invoices/adapters/outbound/postgres.ts")
	if err := os.MkdirAll(filepath.Dir(adapter), 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(adapter, []byte("export const Postgres = {}\n"), 0644); err != nil {
		t.Fatal(err)
	}
	runner := &replayRunner{}
	steps := []Step{{Kind: "adapter", Target: "invoices/postgres", Args: []string{"outbound", "--implements", "Store", "--bind", "--driver", "postgres"}}}
	result, err := Prepare(dir, project.Default("demo", "typescript"), steps, runner, false, "")
	if err != nil || len(result.Files) != 0 || runner.inspections != 1 || runner.checks != 1 || result.BeforeFacts != result.AfterFacts {
		t.Fatalf("unexpected replay: checks=%d inspections=%d files=%v err=%v", runner.checks, runner.inspections, result.Files, err)
	}
}

func TestPlanPreservesNarrowPortsAndRequiresAnExplicitExtension(t *testing.T) {
	for _, language := range []string{"go", "typescript"} {
		t.Run(language, func(t *testing.T) {
			const read = "port:orders/inbound/Read"
			const write = "port:orders/inbound/Write"
			id := "provider:orders/Orders"
			if language == "typescript" {
				id += "Service"
			}
			app := func(ports ...string) ir.Application {
				return ir.Application{Language: language, Modules: []ir.Module{{ID: "module:orders", Providers: []ir.Provider{{ID: id, Constructor: "Orders", Ports: ports}}}}}
			}
			steps := []Step{
				{Kind: "service", Target: "orders/orders"},
				{Kind: "port", Target: "orders/read", Args: []string{"inbound", "--implementation", "Orders"}},
				{Kind: "port", Target: "orders/write", Args: []string{"inbound", "--implementation", "Orders"}},
			}
			before, after := app(read), app(read, write)
			for _, initial := range []ir.Application{before, after} {
				if err := preserveGraph(initial, after, steps); err != nil {
					t.Fatal(err)
				}
			}
			for _, tc := range []struct {
				before, after ir.Application
				steps         []Step
			}{
				{after, before, steps},
				{before, after, steps[:2]},
				{after, after, steps[:1]},
				{before, app(read, write, "port:orders/inbound/Other"), steps},
				{before, app(write), steps},
			} {
				if err := preserveGraph(tc.before, tc.after, tc.steps); err == nil {
					t.Errorf("accepted unrequested graph change: %+v", tc)
				}
			}
		})
	}
}

func (testRunner) Inspect(dir string) (ir.Application, error) {
	app := ir.Application{Version: ir.Version, Language: "go", Modules: []ir.Module{}}
	if _, err := os.Stat(filepath.Join(dir, "quote.go")); err == nil {
		app.Modules = append(app.Modules, ir.Module{ID: "module:shipping", Providers: []ir.Provider{{
			ID: "provider:shipping/Quote", Constructor: "NewQuote", Scope: "application",
			Ports: []string{"port:shipping/inbound/Quote"}, Source: ir.Location{File: "quote.go", Line: 1},
		}}})
	}
	return app, nil
}

func (testRunner) Generate(dir string, _ Step) error {
	return os.WriteFile(filepath.Join(dir, "quote.go"), []byte("package quote\n"), 0644)
}

func (testRunner) Exists(dir string, _ Step) (bool, error) {
	_, err := os.Stat(filepath.Join(dir, "quote.go"))
	if os.IsNotExist(err) {
		return false, nil
	}
	return err == nil, err
}

func (testRunner) Verify(string) error { return nil }

func TestPlanPreviewAndApply(t *testing.T) {
	root := t.TempDir()
	manifest := project.Default("shipping", "go")
	steps := []Step{{Kind: "service", Target: "shipping/quote"}}
	plan, err := Prepare(root, manifest, steps, testRunner{}, false, "")
	if err != nil || len(plan.Files) != 1 {
		t.Fatalf("preview: %+v, %v", plan, err)
	}
	path := filepath.Join(root, "quote.go")
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Fatal("preview wrote to the project")
	}
	if _, err := Prepare(root, manifest, steps, testRunner{}, true, "other-plan"); err == nil {
		t.Fatal("apply accepted a different plan")
	}
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Fatal("unexpected plan wrote to the project")
	}
	applied, err := Prepare(root, manifest, steps, testRunner{}, true, plan.ID)
	if err != nil || applied.ID != plan.ID {
		t.Fatalf("apply: %+v, %v", applied, err)
	}
	repeat, err := Prepare(root, manifest, steps, testRunner{}, false, "")
	if err != nil || len(repeat.Files) != 0 {
		t.Fatalf("repeated plan: %+v, %v", repeat, err)
	}
}

func TestParseApplicationRejectsInvalidRequests(t *testing.T) {
	for _, input := range []string{
		"version: 1\nmodules: []",
		"version: 1\ngenerate: [{kind: service, target: ../../outside}]",
		"version: 1\ngenerate: [{kind: service, target: shipping/quote, args: [--framework, other]}]",
		"version: 1\nmodules: [{name: shipping, services: [{name: quote, transports: [http, http]}]}]",
		"version: 1\nmodules: [{name: shipping, services: [{name: quote, unknown: true}]}]",
	} {
		if _, err := ParseSpec([]byte(input)); err == nil {
			t.Errorf("accepted %s", input)
		}
	}
}

type legacyIdentityRunner struct {
	testRunner
	t      *testing.T
	tamper bool
}

func (runner legacyIdentityRunner) Inspect(dir string) (ir.Application, error) {
	manifest, err := project.Load(dir)
	if err != nil || manifest.Name != "legacy-orders" || !manifest.Legacy {
		runner.t.Fatalf("stage identity = %+v, %v", manifest, err)
	}
	// Nested Wire inventories the current directory while the hint is live.
	runner.t.Run("nested inventory", func(t *testing.T) {
		t.Chdir(dir)
		root, err := os.OpenRoot(".")
		if err != nil {
			t.Fatal(err)
		}
		defer root.Close()
		files, err := Inventory(root, manifest.Config.Directory)
		if err != nil {
			t.Fatal(err)
		}
		if string(files[filepath.Join(".GROOT", "notes")].Data) != "keep me" {
			t.Fatal("nested staging omitted an ordinary .GROOT file")
		}
		for path := range files {
			if strings.EqualFold(filepath.ToSlash(path), ".groot/staged-project-name") {
				t.Fatal("nested staging would copy the identity hint")
			}
		}
	})
	return runner.testRunner.Inspect(dir)
}

func (runner legacyIdentityRunner) ValidateIntent(dir string, steps []Step) (string, error) {
	if runner.tamper && len(steps) > 0 {
		return "", os.WriteFile(filepath.Join(dir, "groot.yaml"), []byte("version: 1\nname: legacy-orders\nlanguage: go\n"), 0644)
	}
	return "legacy-orders", nil
}

func TestPlanKeepsLegacyIdentityPrivate(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "legacy-orders")
	if err := os.Mkdir(dir, 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "go.mod"), []byte("module example.com/legacy\n"), 0644); err != nil {
		t.Fatal(err)
	}
	notes := filepath.Join(dir, ".GROOT", "notes")
	if err := os.Mkdir(filepath.Dir(notes), 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(notes, []byte("keep me"), 0644); err != nil {
		t.Fatal(err)
	}
	manifest, err := project.Load(dir)
	if err != nil {
		t.Fatal(err)
	}
	steps := []Step{{Kind: "service", Target: "shipping/quote"}}
	runner := legacyIdentityRunner{t: t}
	plan, err := Prepare(dir, manifest, steps, runner, false, "")
	if err != nil || len(plan.Files) != 1 || plan.Files[0].Path != "quote.go" {
		t.Fatalf("preview exposed staged metadata: %+v, %v", plan, err)
	}
	runner.tamper = true
	if _, err := Prepare(dir, manifest, steps, runner, true, plan.ID); err == nil || err.Error() != "staged legacy project identity changed" {
		t.Fatalf("expected changed stage identity error, got %v", err)
	}
	if _, err := os.Lstat(filepath.Join(dir, "quote.go")); !os.IsNotExist(err) {
		t.Fatalf("failed apply wrote generated source: %v", err)
	}
	runner.tamper = false
	applied, err := Prepare(dir, manifest, steps, runner, true, plan.ID)
	if err != nil || applied.ID != plan.ID {
		t.Fatalf("apply: %+v, %v", applied, err)
	}
	for _, name := range []string{"groot.yaml", ".groot/staged-project-name", ".GROOT/staged-project-name"} {
		if _, err := os.Lstat(filepath.Join(dir, name)); !os.IsNotExist(err) {
			t.Fatalf("apply published staging metadata %s: %v", name, err)
		}
	}
	if got, err := os.ReadFile(notes); err != nil || string(got) != "keep me" {
		t.Fatalf("apply modified .GROOT notes: %q, %v", got, err)
	}
}
