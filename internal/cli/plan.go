package cli

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"

	"github.com/techsavvyash/groot/internal/filetree"
	"github.com/techsavvyash/groot/internal/ir"
	"github.com/techsavvyash/groot/internal/planning"
	"github.com/techsavvyash/groot/internal/project"
)

type planOptions struct {
	JSON   bool
	DryRun bool
	Expect string
	Args   []string
}

func parsePlanOptions(args []string) (planOptions, error) {
	var options planOptions
	for i := 0; i < len(args); i++ {
		arg := args[i]
		switch {
		case arg == "--json":
			options.JSON = true
		case arg == "--dry-run":
			options.DryRun = true
		case arg == "--expect":
			i++
			if i == len(args) || args[i] == "" || strings.HasPrefix(args[i], "-") {
				return options, errors.New("--expect requires a plan identifier")
			}
			options.Expect = args[i]
		case strings.HasPrefix(arg, "--expect="):
			options.Expect = strings.TrimPrefix(arg, "--expect=")
			if options.Expect == "" {
				return options, errors.New("--expect requires a plan identifier")
			}
		default:
			options.Args = append(options.Args, arg)
		}
	}
	return options, nil
}

func runGeneration(args []string) error {
	options, err := parsePlanOptions(args)
	if err != nil {
		return err
	}
	if len(options.Args) < 2 || options.Expect != "" {
		return errors.New(usage)
	}
	if options.DryRun {
		return runPlan(options, false)
	}
	if options.JSON || len(options.Args) != 2 {
		return errors.New(usage)
	}
	return generateProject(options.Args[0], options.Args[1])
}

func runPlanCommand(command string, args []string) error {
	options, err := parsePlanOptions(args)
	if err != nil {
		return err
	}
	if options.DryRun || command == "plan" && options.Expect != "" || len(options.Args) == 1 {
		return errors.New(usage)
	}
	return runPlan(options, command == "apply")
}

func runPlan(options planOptions, apply bool) error {
	manifest, err := project.Load(".")
	if err != nil {
		return err
	}
	var steps []planning.Step
	if len(options.Args) >= 2 {
		steps = []planning.Step{{Kind: options.Args[0], Target: options.Args[1], Args: options.Args[2:]}}
	} else {
		root, err := os.OpenRoot(".")
		if err != nil {
			return err
		}
		file, err := filetree.Read(root, "application.yaml")
		root.Close()
		if err != nil {
			return err
		}
		if !file.Exists() {
			return errors.New("application.yaml is required")
		}
		steps, err = planning.ParseSpec(file.Data)
		if err != nil {
			return err
		}
	}
	executable, err := os.Executable()
	if err != nil {
		return err
	}
	plan, err := planning.Prepare(".", manifest, steps, planRunner{executable, manifest.Language}, apply, options.Expect)
	if err != nil {
		return err
	}
	if options.JSON {
		return writeConfigJSON(plan)
	}
	verb := "Plan"
	if apply {
		verb = "Applied plan"
	}
	fmt.Printf("%s %s\n", verb, plan.ID)
	for _, change := range plan.Files {
		fmt.Printf("  %s %s\n", change.Action, change.Path)
	}
	if len(plan.Files) == 0 {
		fmt.Println("No changes")
	}
	return nil
}

type planRunner struct {
	executable string
	language   string
}

func (runner planRunner) call(dir string, args ...string) ([]byte, error) {
	cmd := exec.Command(runner.executable, args...)
	cmd.Dir = dir
	if runner.language == "go" {
		cmd.Env = append(os.Environ(), "GOWORK=off")
	}
	output, err := cmd.CombinedOutput()
	if err != nil {
		return nil, fmt.Errorf("groot %s: %w\n%s", strings.Join(args, " "), err, strings.TrimSpace(string(output)))
	}
	return output, nil
}

func (runner planRunner) Inspect(dir string) (ir.Application, error) {
	var app ir.Application
	output, err := runner.call(dir, "inspect", "--json")
	if err != nil {
		return app, err
	}
	if err := json.Unmarshal(output, &app); err != nil {
		return app, errors.New("invalid inspection response")
	}
	return app, app.Validate()
}

func (runner planRunner) Generate(dir string, step planning.Step) error {
	_, err := runner.call(dir, append([]string{"generate", step.Kind, step.Target}, step.Args...)...)
	return err
}

func (runner planRunner) Verify(dir string) error {
	if runner.language == "go" {
		_, err := runner.call(dir, "wire")
		return err
	}
	if _, err := runner.call(dir, "wire"); err != nil {
		return err
	}
	compiler := filepath.Join(dir, "node_modules", ".bin", "tsc")
	if _, err := os.Stat(compiler); errors.Is(err, os.ErrNotExist) {
		return errors.New("install TypeScript project dependencies before planning generation")
	} else if err != nil {
		return err
	}
	cmd := exec.Command(compiler, "--noEmit", "--incremental", "false")
	cmd.Dir = dir
	if output, err := cmd.CombinedOutput(); err != nil {
		return typeScriptCommandError("typecheck planned TypeScript project", string(output), err)
	}
	return nil
}

func (runner planRunner) Exists(dir string, step planning.Step) (bool, error) {
	feature, name, _ := strings.Cut(step.Target, "/")
	if runner.language == "go" {
		base := filepath.Join(dir, "internal", feature)
		var paths []string
		switch step.Kind {
		case "service":
			paths = []string{"app", "ports/inbound"}
		case "http":
			paths = []string{"adapters/inbound/httpapi"}
		case "mcp":
			paths = []string{"adapters/inbound/mcp"}
		}
		for _, relative := range paths {
			if _, err := os.Stat(filepath.Join(base, relative, name+".go")); err != nil {
				if errors.Is(err, os.ErrNotExist) {
					return false, nil
				}
				return false, err
			}
		}
		return true, nil
	}
	var operations []struct {
		Feature string
		Name    string
		HTTP    bool
		MCP     bool
	}
	data, err := os.ReadFile(filepath.Join(dir, ".groot.json"))
	if err != nil {
		return false, err
	}
	if err := json.Unmarshal(data, &operations); err != nil {
		return false, errors.New("invalid TypeScript Groot metadata")
	}
	for _, operation := range operations {
		if operation.Feature == feature && operation.Name == name {
			return step.Kind == "service" || step.Kind == "http" && operation.HTTP ||
				step.Kind == "mcp" && operation.MCP, nil
		}
	}
	return false, nil
}
