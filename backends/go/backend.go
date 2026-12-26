// Package golang coordinates scaffolding, architecture checks, Wire and native builds.
package golang

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"

	check "github.com/techsavvyash/groot/backends/go/analysis"
	scaffold "github.com/techsavvyash/groot/backends/go/generators"
)

func New(name, path, local string) error { return scaffold.New(name, path, local) }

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
	diagnostics, err := check.Scan(root)
	if err != nil {
		diagnostics = []check.Diagnostic{{Rule: "GRT100", Remediation: err.Error()}}
	} else if len(diagnostics) == 0 {
		if err = wire(ctx, root, update); err != nil {
			diagnostics = append(diagnostics, check.Diagnostic{Rule: "GRT201", File: "cmd/service/wire.go", Remediation: err.Error()})
		}
	}
	return diagnostics
}

func serviceRoot(root string) error {
	if _, err := os.Stat(filepath.Join(root, "cmd/service/main.go")); err != nil {
		return fmt.Errorf("run from the service directory: %w", err)
	}
	return nil
}

func wire(ctx context.Context, root string, update bool) error {
	if err := serviceRoot(root); err != nil {
		return err
	}
	if err := scaffold.Injector(root, update); err != nil {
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
		return fmt.Errorf("check providers and run groot wire (%w)\n%s", err, strings.TrimSpace(string(data)))
	}
	return nil
}

func Build(path string) error {
	cmd := exec.Command("go", "build", "-o", path, "./cmd/service")
	cmd.Stdout, cmd.Stderr = os.Stdout, os.Stderr
	return cmd.Run()
}

// Launch the binary directly so SIGTERM reaches Groot's graceful shutdown path.
func Serve(env ...string) error {
	dir, err := os.MkdirTemp("", "groot-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(dir)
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
