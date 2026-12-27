package cli

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"

	"github.com/techsavvyash/groot/internal/backendprotocol"
	"github.com/techsavvyash/groot/internal/fullmodel"
	"github.com/techsavvyash/groot/internal/ir"
	"github.com/techsavvyash/groot/internal/irjson"
	"github.com/techsavvyash/groot/internal/project"
	"github.com/techsavvyash/groot/internal/toolkit"
)

const typeScriptRuntime = "@groot/typescript-runtime"

func typeScriptFramework(root string) (string, error) {
	root, err := toolkit.FindForLanguage(root, "typescript")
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

func ensureTypeScriptRuntime(root, dir, workspace string) error {
	for _, file := range []string{"index.js", "index.d.ts"} {
		path := filepath.Join(root, "runtimes", dir, "dist", file)
		if info, err := os.Stat(path); err == nil && info.Mode().IsRegular() {
			continue
		}
		if err := runNativeCommand(root, "npm", "run", "build", "--workspace", workspace); err != nil {
			return fmt.Errorf("build %s (install workspace dependencies with npm ci in %s): %w", workspace, root, err)
		}
		break
	}
	return nil
}

func newTypeScriptProject(parent, name, framework string, pin bool) error {
	root, err := typeScriptFramework(framework)
	if err != nil {
		return err
	}
	if err := ensureTypeScriptRuntime(root, "typescript", typeScriptRuntime); err != nil {
		return err
	}
	// A pinned starter includes the optional storage package for offline
	// generation. Build its distributable before creating the project directory.
	if pin {
		if _, err := os.Stat(filepath.Join(root, "runtimes", "typescript-storage")); err == nil {
			if err := ensureTypeScriptRuntime(root, "typescript-storage", "@groot/typescript-storage"); err != nil {
				return err
			}
		} else if !os.IsNotExist(err) {
			return fmt.Errorf("locate TypeScript storage runtime: %w", err)
		}
	}
	args := []string{typeScriptScript(root, "scaffold"), "new", name}
	if pin {
		args = append(args, "--pinned")
	}
	if err := runNativeCommand(parent, "node", args...); err != nil {
		return err
	}
	dir := filepath.Join(parent, name)
	if pin {
		if err := toolkit.Vendor(dir, root, "typescript"); err != nil {
			return err
		}
	}
	return runNativeCommand(dir, "npm", "install", "--include=dev", "--ignore-scripts", "--no-fund", "--no-audit")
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
	data, err := backendprotocol.Call(root, "inspect", ".")
	if err != nil {
		return app, err
	}
	app, err = ir.Decode(data)
	if err != nil {
		return app, fmt.Errorf("decode TypeScript IR: %w", err)
	}
	if app.Language != "typescript" {
		return app, fmt.Errorf("TypeScript backend returned IR for language %q", app.Language)
	}
	return app, nil
}

func runTypeScript(action string, asJSON bool, manifest project.Manifest, launch launchOptions, evidence modelEvidence) error {
	if action == "wire" || action == "dev" {
		evidence = modelEvidence{} // Wiring can change facts used by the graph check.
		root, err := typeScriptFramework("")
		if err != nil {
			return err
		}
		if err := managedTypeScriptWire(".", root, manifest.Config.Directory); err != nil || action == "wire" {
			return err
		}
	}
	if err := checkTypeScript(asJSON, manifest, evidence); err != nil {
		return err
	}
	if action == "check" {
		return nil
	}
	if action == "test" {
		return runNativeCommand(".", "npm", "test")
	}
	// Keep stdin and stdout reserved for the service. Even npm's default
	// script banner is invalid on a JSON-RPC stream.
	build := exec.Command("npm", "run", "build")
	build.Stdout, build.Stderr = os.Stderr, os.Stderr
	if err := guardTypeScriptScript("build", build.Run); err != nil {
		return fmt.Errorf("npm run build: %w", err)
	}
	if action == "build" {
		return nil
	}
	return serveTypeScript(launch.environment(manifest))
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

// A review contains the results of one read-only backend invocation. It
// cannot replace the project's own typecheck or a post-script inspection.
type typeScriptReview struct {
	Model         map[string]any         `json:"model"`
	Diagnostics   []typeScriptDiagnostic `json:"diagnostics"`
	Contracts     typeScriptContracts    `json:"contracts"`
	WiringChecked bool                   `json:"wiringChecked"`
}

func reviewTrackedTypeScript(manifest project.Manifest) (modelEvidence, error) {
	if manifest.Language != "typescript" {
		return modelEvidence{}, nil
	}
	projectRoot, err := os.OpenRoot(".")
	if err != nil {
		return modelEvidence{}, err
	}
	defer projectRoot.Close()
	if tracked, err := hasTrackedContracts(projectRoot); err != nil || !tracked {
		return modelEvidence{}, err
	}
	framework, err := typeScriptFramework("")
	if err != nil {
		return modelEvidence{}, err
	}
	data, err := backendprotocol.Call(framework, "review-contracts", ".")
	if errors.Is(err, backendprotocol.ErrUnsupportedOperation) {
		// Earlier backends still run the separate contracts, check, model
		// and check-wire operations.
		return modelEvidence{}, nil
	}
	if err != nil {
		return modelEvidence{}, err
	}
	var review typeScriptReview
	if irjson.Decode(data, &review) != nil || !review.WiringChecked || review.Diagnostics == nil {
		return modelEvidence{}, errors.New("incomplete TypeScript contract review")
	}
	for _, key := range []string{"modules", "hosts", "diagnostics"} {
		if _, ok := review.Model[key].([]any); !ok {
			return modelEvidence{}, errors.New("invalid TypeScript review model")
		}
	}
	evidence := modelEvidence{native: review.Model, review: &review}
	contracts, err := encodeContracts(review.Contracts.OpenAPI, review.Contracts.Tools)
	if err != nil {
		return evidence, err
	}
	return evidence, compareContracts(projectRoot, contracts)
}

func checkTypeScript(asJSON bool, manifest project.Manifest, evidence modelEvidence) error {
	diagnostics := []typeScriptDiagnostic{}
	var inputErr error
	if evidence.review != nil {
		diagnostics = evidence.review.Diagnostics
	} else {
		root, err := typeScriptFramework("")
		if err != nil {
			return err
		}
		data, err := backendprotocol.Call(root, "check", ".")
		if err != nil {
			return err
		}
		if irjson.Decode(data, &diagnostics) != nil || diagnostics == nil {
			return errors.New("invalid TypeScript architecture diagnostics")
		}
	}
	if len(diagnostics) == 0 {
		var err error
		native := evidence.native
		if native == nil {
			native, err = inspectTypeScriptModel(".")
		}
		if err == nil {
			err = fullmodel.ValidateNativeIdentity(native, manifest.Name, manifest.Language)
		}
		if err != nil {
			diagnostics = append(diagnostics, typeScriptContractDiagnostic(err))
		} else {
			diagnostics = append(diagnostics, typeScriptGraphDiagnostics(native)...)
		}
	}
	if len(diagnostics) == 0 && evidence.review == nil {
		if err := checkTypeScriptWiring(); err != nil {
			diagnostics = append(diagnostics, typeScriptDiagnostic{Rule: "GRT201", Remediation: err.Error()})
		}
	}
	if len(diagnostics) == 0 {
		var data []byte
		var nativeErr error
		err := guardTypeScriptScript("typecheck", func() error {
			data, nativeErr = exec.Command("npm", "run", "--silent", "typecheck").CombinedOutput()
			return nativeErr
		})
		if nativeErr != nil {
			diagnostics = append(diagnostics, nativeTypeScriptDiagnostics(string(data))...)
		} else if err != nil {
			inputErr = err
			d := typeScriptDiagnostic{Rule: "GRT100", Remediation: err.Error()}
			var change *scriptInputChange
			if errors.As(err, &change) {
				d.File = change.path
				switch {
				case change.path == "api/"+contractOpenAPI, change.path == "api/"+contractTools:
					d.Rule = "GRT401"
				case filepath.Base(change.path) == "groot.model.yaml":
					d.Rule = "GRT301"
					if modelErr := checkAuthoredModelAt(".", "typescript"); modelErr != nil {
						inputErr = fmt.Errorf("%w: %w", err, modelErr)
						d.Remediation = inputErr.Error()
					}
				}
			}
			diagnostics = append(diagnostics, d)
		}
	}
	if asJSON {
		if err := json.NewEncoder(os.Stdout).Encode(diagnostics); err != nil {
			return err
		}
	} else if inputErr != nil {
		return fmt.Errorf("%s: %w", diagnostics[0].Rule, inputErr)
	} else {
		for _, d := range diagnostics {
			fmt.Fprintf(os.Stderr, "%s %s:%d:%d %s\n", d.Rule, d.File, d.Line, d.Column, d.Message)
			if len(d.Chain) > 0 {
				fmt.Fprintln(os.Stderr, strings.Join(d.Chain, " → "))
			}
			fmt.Fprintln(os.Stderr, d.Remediation)
		}
	}
	if len(diagnostics) > 0 {
		if inputErr != nil {
			return inputErr
		}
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
