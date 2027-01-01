// Package golang coordinates scaffolding, architecture checks, Wire and native builds.
package golang

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"

	check "github.com/techsavvyash/groot/backends/go/analysis"
	"github.com/techsavvyash/groot/backends/go/declarations"
	scaffold "github.com/techsavvyash/groot/backends/go/generators"
	"github.com/techsavvyash/groot/backends/go/source"
	"github.com/techsavvyash/groot/internal/project"
)

func New(name, path, local string) error { return scaffold.New(name, path, local) }

func NewAt(parent, name, path, local string) error { return scaffold.NewAt(parent, name, path, local) }

func Generate(kind, target string) error {
	if err := serviceRoot("."); err != nil {
		return err
	}
	return scaffold.Generate(kind, target)
}

// GenerateAt writes source for a Go project at root.
func GenerateAt(root, kind, target string, args ...string) error {
	return scaffold.GenerateAt(root, kind, target, args...)
}

// RefactorAt moves Go module declarations between layouts.
func RefactorAt(root, kind, target string, args ...string) error {
	return scaffold.RefactorAt(root, kind, target, args...)
}

func Verify(update bool) []check.Diagnostic { return VerifyAt(".", update) }

func VerifyAt(root string, update bool) []check.Diagnostic {
	return VerifyAtContext(context.Background(), root, update)
}

func VerifyAtContext(ctx context.Context, root string, update bool) []check.Diagnostic {
	loader := source.NewLoader(ctx)
	diagnostics, err := check.ScanWithLoader(root, loader)
	if err != nil {
		if graph := declarationDiagnostics(root, err); len(graph) > 0 {
			return graph
		}
		return []check.Diagnostic{{Rule: "GRT100", Remediation: err.Error()}}
	} else if len(diagnostics) == 0 {
		if err = wire(ctx, root, update, loader); err != nil {
			var native *wireFailure
			graph := declarationDiagnostics(root, err)
			if len(graph) == 0 && errors.As(err, &native) {
				graph = wireGraphDiagnostics(root, native.output)
			}
			if len(graph) == 0 {
				remediation := err.Error()
				if native != nil {
					remediation = "Check native provider declarations and run groot wire to regenerate the injector."
				}
				graph = []check.Diagnostic{{Rule: "GRT201", File: "cmd/service/wire.go", Remediation: remediation}}
			}
			diagnostics = append(diagnostics, graph...)
		}
	}
	return diagnostics
}

func declarationDiagnostics(root string, err error) []check.Diagnostic {
	if grouped, ok := err.(interface{ Unwrap() []error }); ok {
		var diagnostics []check.Diagnostic
		for _, cause := range grouped.Unwrap() {
			diagnostics = append(diagnostics, declarationDiagnostics(root, cause)...)
		}
		return diagnostics
	}
	var declaration *declarations.GraphError
	if !errors.As(err, &declaration) {
		return nil
	}
	d := check.Diagnostic{Rule: declaration.Rule, Chain: declaration.Chain, Remediation: declaration.Remediation}
	absolute, _ := filepath.Abs(root)
	setWirePosition(&d, absolute, []string{declaration.Position.Filename, strconv.Itoa(declaration.Position.Line), strconv.Itoa(declaration.Position.Column)})
	return []check.Diagnostic{d}
}

func serviceRoot(root string) error {
	if _, err := os.Stat(filepath.Join(root, "cmd/service/main.go")); err != nil {
		return fmt.Errorf("run from the service directory: %w", err)
	}
	return nil
}

func wire(ctx context.Context, root string, update bool, loader *source.Loader) error {
	if err := serviceRoot(root); err != nil {
		return err
	}
	if err := scaffold.InjectorWithLoader(root, update, loader); err != nil {
		return err
	}
	action := "diff"
	if update {
		action = "gen"
	}
	cmd := exec.CommandContext(ctx, "go", "tool", "wire", action, "-generate_command=go tool wire", "./cmd/service")
	cmd.Dir = root
	data, err := cmd.CombinedOutput()
	if err != nil {
		return &wireFailure{cause: err, output: strings.TrimSpace(string(data))}
	}
	return nil
}

type wireFailure struct {
	cause  error
	output string
}

func (e *wireFailure) Error() string {
	return fmt.Sprintf("check providers and run groot wire (%v)\n%s", e.cause, e.output)
}

func Build(path string) error {
	cmd := exec.Command("go", "build", "-o", path, "./cmd/service")
	cmd.Stdout, cmd.Stderr = os.Stdout, os.Stderr
	return cmd.Run()
}

// Launch the binary directly so SIGTERM reaches Groot's graceful shutdown path.
func Serve(env ...string) error {
	workspace, err := project.NewStage(".", "run-")
	if err != nil {
		return err
	}
	defer workspace.Close()
	dir := workspace.Dir
	binary := filepath.Join(dir, "service")
	if err := Build(binary); err != nil {
		return err
	}
	cmd := exec.Command(binary)
	cmd.Env = env
	cmd.Stdin, cmd.Stdout, cmd.Stderr = os.Stdin, os.Stdout, os.Stderr
	signals := make(chan os.Signal, 1)
	signal.Notify(signals, os.Interrupt, syscall.SIGTERM)
	defer signal.Stop(signals)
	if err := cmd.Start(); err != nil {
		return err
	}
	done := make(chan error, 1)
	go func() { done <- cmd.Wait() }()
	select {
	case err := <-done:
		return err
	case sig := <-signals:
		_ = cmd.Process.Signal(sig)
		return <-done
	}
}
