package cli

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"runtime"
	"strings"
	"syscall"

	"github.com/techsavvyash/groot/internal/ir"
	"github.com/techsavvyash/groot/internal/project"
)

const typeScriptRuntime = "@groot/typescript-runtime"

func typeScriptFramework(root string) (string, error) {
	if root == "" {
		root = os.Getenv("GROOT_FRAMEWORK")
	}
	if root == "" {
		_, source, _, _ := runtime.Caller(0)
		root = filepath.Join(filepath.Dir(source), "../..")
	}
	root, err := filepath.Abs(root)
	if err != nil {
		return "", err
	}
	if _, err := os.Stat(typeScriptScript(root, "scaffold")); err != nil {
		return "", fmt.Errorf("find TypeScript backend in %s: %w (set GROOT_FRAMEWORK or pass --framework to groot new)", root, err)
	}
	return root, nil
}

func typeScriptScript(root, name string) string {
	return filepath.Join(root, "backends", "typescript", "src", name+".ts")
}

func newTypeScriptProject(name, framework string) error {
	root, err := typeScriptFramework(framework)
	if err != nil {
		return err
	}
	runtimeDir := filepath.Join(root, "runtimes", "typescript")
	for _, name := range []string{"index.js", "index.d.ts"} {
		if _, err := os.Stat(filepath.Join(runtimeDir, "dist", name)); err != nil {
			if err := runNativeCommand(root, "npm", "run", "build", "--workspace", typeScriptRuntime); err != nil {
				return fmt.Errorf("build TypeScript runtime (install workspace dependencies with npm ci in %s): %w", root, err)
			}
			break
		}
	}
	if err := runNativeCommand(".", "node", typeScriptScript(root, "scaffold"), "new", name); err != nil {
		return err
	}
	return runNativeCommand(name, "npm", "install", "--install-links", "--no-fund", "--no-audit")
}

func generateTypeScript(kind, target string) error {
	root, err := typeScriptFramework("")
	if err != nil {
		return err
	}
	return runNativeCommand(".", "node", typeScriptScript(root, "scaffold"), "generate", kind, target)
}

func inspectTypeScript() (ir.Application, error) {
	var app ir.Application
	root, err := typeScriptFramework("")
	if err != nil {
		return app, err
	}
	cmd := exec.Command("node", typeScriptScript(root, "cli"), ".")
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	data, err := cmd.Output()
	if err != nil {
		return app, typeScriptCommandError("inspect TypeScript declarations", stderr.String(), err)
	}
	if err := json.Unmarshal(data, &app); err != nil {
		return app, fmt.Errorf("decode TypeScript IR: %w", err)
	}
	if app.Language != "typescript" {
		return app, fmt.Errorf("TypeScript backend returned IR for language %q", app.Language)
	}
	if err := app.Validate(); err != nil {
		return app, fmt.Errorf("validate TypeScript IR: %w", err)
	}
	return app, nil
}

func runTypeScript(action string, asJSON bool, manifest project.Manifest) error {
	if action == "wire" || action == "dev" {
		root, err := typeScriptFramework("")
		if err != nil {
			return err
		}
		if err := runNativeCommand(".", "node", typeScriptScript(root, "scaffold"), "wire"); err != nil || action == "wire" {
			return err
		}
	}
	if err := checkTypeScript(asJSON); err != nil {
		return err
	}
	if action == "check" {
		return nil
	}
	if action == "test" {
		return runNativeCommand(".", "npm", "test")
	}
	if err := runNativeCommand(".", "npm", "run", "build"); err != nil {
		return err
	}
	if action == "build" {
		return nil
	}
	return serveTypeScript(runtimeEnvironment(manifest))
}

type typeScriptDiagnostic struct {
	Rule        string   `json:"rule"`
	File        string   `json:"file,omitempty"`
	Line        int      `json:"line,omitempty"`
	Column      int      `json:"column,omitempty"`
	Chain       []string `json:"chain,omitempty"`
	Message     string   `json:"message,omitempty"`
	Remediation string   `json:"remediation"`
}

func checkTypeScript(asJSON bool) error {
	diagnostics := []typeScriptDiagnostic{}
	if _, err := inspectTypeScript(); err != nil {
		diagnostics = append(diagnostics, typeScriptDiagnostic{Rule: "GRT100", Remediation: err.Error()})
	} else if err := checkTypeScriptWiring(); err != nil {
		diagnostics = append(diagnostics, typeScriptDiagnostic{Rule: "GRT201", Remediation: err.Error()})
	} else {
		root, err := typeScriptFramework("")
		if err != nil {
			return err
		}
		cmd := exec.Command("node", typeScriptScript(root, "check-cli"), ".")
		var stderr bytes.Buffer
		cmd.Stderr = &stderr
		data, runErr := cmd.Output()
		if len(data) > 0 {
			if err := json.Unmarshal(data, &diagnostics); err != nil {
				return fmt.Errorf("decode TypeScript diagnostics: %w", err)
			}
		} else if runErr != nil {
			return typeScriptCommandError("analyze TypeScript project", stderr.String(), runErr)
		}
		if runErr != nil && len(diagnostics) == 0 {
			return typeScriptCommandError("analyze TypeScript project", stderr.String(), runErr)
		}
		if len(diagnostics) == 0 {
			if data, err := exec.Command("npm", "run", "--silent", "typecheck").CombinedOutput(); err != nil {
				diagnostics = append(diagnostics, typeScriptDiagnostic{Rule: "GRT100", Remediation: typeScriptCommandError("typecheck TypeScript project", string(data), err).Error()})
			}
		}
	}
	if asJSON {
		if err := json.NewEncoder(os.Stdout).Encode(diagnostics); err != nil {
			return err
		}
	} else {
		for _, d := range diagnostics {
			fmt.Fprintf(os.Stderr, "%s %s:%d:%d %s\n%s\n", d.Rule, d.File, d.Line, d.Column, d.Message, d.Remediation)
		}
	}
	if len(diagnostics) > 0 {
		return fmt.Errorf("groot checks failed (%d)", len(diagnostics))
	}
	return nil
}

func checkTypeScriptWiring() error {
	root, err := typeScriptFramework("")
	if err != nil {
		return err
	}
	data, err := exec.Command("node", typeScriptScript(root, "scaffold"), "check-wire").CombinedOutput()
	if err != nil {
		return typeScriptCommandError("check TypeScript settings (run groot wire)", string(data), err)
	}
	return nil
}

func typeScriptCommandError(action, output string, err error) error {
	if details := strings.TrimSpace(output); details != "" {
		return fmt.Errorf("%s (%w)\n%s", action, err, details)
	}
	return fmt.Errorf("%s: %w", action, err)
}

func runNativeCommand(dir, program string, args ...string) error {
	cmd := exec.Command(program, args...)
	cmd.Dir = dir
	cmd.Stdin, cmd.Stdout, cmd.Stderr = os.Stdin, os.Stdout, os.Stderr
	if err := cmd.Run(); err != nil {
		return fmt.Errorf("%s %s: %w", program, strings.Join(args, " "), err)
	}
	return nil
}

func serveTypeScript(env []string) error {
	cmd := exec.Command("node", filepath.Join("dist", "index.js"))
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
