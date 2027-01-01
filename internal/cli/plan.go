package cli

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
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
	Target planning.Application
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
		case arg == "--lang" || strings.HasPrefix(arg, "--lang="),
			arg == "--project" || strings.HasPrefix(arg, "--project="),
			arg == "--module" || strings.HasPrefix(arg, "--module="):
			key, value, inline := strings.Cut(arg, "=")
			if !inline {
				i++
				if i < len(args) {
					value = args[i]
				}
			}
			if value == "" || strings.HasPrefix(value, "-") {
				return options, fmt.Errorf("%s requires a value", key)
			}
			field := map[string]*string{
				"--lang":    &options.Target.Language,
				"--project": &options.Target.Name,
				"--module":  &options.Target.Module,
			}[key]
			if *field != "" {
				return options, fmt.Errorf("duplicate %s", key)
			}
			*field = value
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
	if options.Expect != "" || options.Target != (planning.Application{}) {
		return errors.New(usage)
	}
	step, err := parseGenerationStep(options.Args)
	if err != nil {
		return err
	}
	if options.DryRun {
		return executePlan(options, []planning.Step{step}, false)
	}
	if options.JSON {
		return errors.New(usage)
	}
	return generateProject(step)
}

func parseGenerationStep(args []string) (planning.Step, error) {
	if len(args) < 2 {
		return planning.Step{}, errors.New(usage)
	}
	step := planning.Step{Kind: args[0], Target: args[1], Args: args[2:]}
	if (step.Kind == "port" || step.Kind == "adapter") && (step.Target == "inbound" || step.Target == "outbound") {
		if len(args) < 3 {
			return planning.Step{}, errors.New(usage)
		}
		step.Target, step.Args = args[2], append([]string{args[1]}, args[3:]...)
	}
	var flags []string
	for _, arg := range step.Args {
		if flag, value, ok := strings.Cut(arg, "="); ok && strings.HasPrefix(flag, "--") {
			flags = append(flags, flag, value)
		} else {
			flags = append(flags, arg)
		}
	}
	step.Args = flags
	return step, planning.ValidateStep(step)
}

func runPlanCommand(command string, args []string) error {
	options, err := parsePlanOptions(args)
	if err != nil {
		return err
	}
	if options.DryRun || command == "plan" && options.Expect != "" {
		return errors.New(usage)
	}
	return runPlan(options, command == "apply")
}

func runPlan(options planOptions, apply bool) error {
	if len(options.Args) >= 2 {
		if options.Target != (planning.Application{}) {
			return errors.New("project overrides require an application YAML file")
		}
		step, err := parseGenerationStep(options.Args)
		if err != nil {
			return err
		}
		return executePlan(options, []planning.Step{step}, apply)
	}
	root, err := os.OpenRoot(".")
	if err != nil {
		return err
	}
	defer root.Close()
	specPath := "groot.yaml"
	if len(options.Args) == 0 {
		// Embedded declarations are authoritative. Continue to read projects
		// whose generator input is a separate version 1 document.
		profile, err := filetree.Read(root, specPath)
		if err != nil {
			return err
		}
		if profile.Exists() {
			_, plan, err := project.ParseDocument(profile.Data)
			if err != nil {
				return fmt.Errorf("groot.yaml: %w", err)
			}
			if plan == nil {
				specPath = "application.yaml"
			}
		} else {
			specPath = "application.yaml"
		}
	}
	if len(options.Args) == 1 {
		specPath = options.Args[0]
		if strings.HasPrefix(specPath, "-") || !filepath.IsLocal(specPath) || slices.Contains(strings.Split(filepath.ToSlash(specPath), "/"), "..") || !strings.HasSuffix(specPath, ".yaml") {
			return errors.New("expected a project-relative application YAML file")
		}
	}
	file, err := filetree.Read(root, specPath)
	if err != nil {
		return err
	}
	if !file.Exists() {
		if len(options.Args) == 0 {
			return errors.New("no generation plan found. Add plan.modules or plan.generate to groot.yaml, or preview a single generator with --dry-run")
		}
		return fmt.Errorf("generation plan %s is missing", specPath)
	}
	spec, err := planning.ParseApplication(file.Data)
	if err != nil {
		return err
	}
	if err := options.selectTarget(&spec); err != nil {
		return err
	}
	if spec.Application == nil {
		return executePlan(options, spec.Steps, apply)
	}
	plan, err := prepareApplicationPlan(root, specPath, file, spec, options.Expect, apply)
	if err != nil {
		return err
	}
	return renderPlan(options, plan, apply)
}

func (options planOptions) selectTarget(spec *planning.Spec) error {
	target := options.Target
	if target == (planning.Application{}) {
		return nil
	}
	if spec.Application == nil {
		return errors.New("project overrides require an application declaration")
	}
	app := *spec.Application
	if target.Name != "" {
		app.Name = target.Name
	}
	if target.Language != "" {
		app.Language = target.Language
		// An input file can declare a Go module and still target Effect.
		if app.Language == "typescript" {
			app.Module = ""
		}
	}
	if target.Module != "" {
		app.Module = target.Module
	}
	if err := app.Validate(); err != nil {
		return err
	}
	spec.Application = &app
	return nil
}

func executePlan(options planOptions, steps []planning.Step, apply bool) error {
	manifest, err := project.Load(".")
	if err != nil {
		return err
	}
	executable, err := os.Executable()
	if err != nil {
		return err
	}
	plan, err := planning.Prepare(".", manifest, steps, &planRunner{executable: executable, name: manifest.Name, language: manifest.Language}, apply, options.Expect)
	if err != nil {
		return err
	}
	return renderPlan(options, plan, apply)
}

func renderPlan(options planOptions, plan planning.Plan, apply bool) error {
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
	} else if plan.CreatesProject {
		if apply {
			fmt.Printf("\nCreated %s (%s). Run cd %s && groot dev\n", plan.Project, plan.Language, plan.Project)
		} else {
			fmt.Printf("\nReviewed target %s (%s)\n%s\n", plan.Project, plan.Language, options.applyCommand(plan.ID))
		}
	}
	return nil
}

func (options planOptions) applyCommand(id string) string {
	args := []string{"groot", "apply"}
	if len(options.Args) == 1 {
		// Quote even a filename containing spaces or shell metacharacters.
		args = append(args, "'"+strings.ReplaceAll(options.Args[0], "'", "'\\''")+"'")
	}
	if options.Target.Language != "" {
		args = append(args, "--lang", options.Target.Language)
	}
	if options.Target.Name != "" {
		args = append(args, "--project", options.Target.Name)
	}
	if options.Target.Module != "" {
		args = append(args, "--module", options.Target.Module)
	}
	return strings.Join(append(args, "--expect", id), " ")
}

type planRunner struct {
	executable  string
	name        string
	language    string
	declared    func(planning.Step) bool
	pristineDir string
	pristineIR  []byte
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
	output, err := runner.call(dir, "inspect", "--json")
	if err != nil {
		return ir.Application{}, err
	}
	app, err := ir.Decode(output)
	if err != nil || app.Language != runner.language {
		return ir.Application{}, errors.New("invalid IR 1.0 inspection response for the project language")
	}
	return app, nil
}

func (runner *planRunner) Generate(dir string, step planning.Step) error {
	runner.pristineDir, runner.pristineIR = "", nil
	_, err := runner.call(dir, nativeGenerationArgs(step)...)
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
	if runner.declared != nil && runner.declared(step) {
		return true, nil
	}
	feature, name, _ := strings.Cut(step.Target, "/")
	base, extension := filepath.Join(dir, "internal", feature), ".go"
	if runner.language == "typescript" {
		base, extension = filepath.Join(dir, "src", "modules", feature), ".ts"
	}
	var files []string
	switch step.Kind {
	case "module":
		if len(step.Args) > 0 {
			_, moduleErr := os.Stat(filepath.Join(base, "module"+extension))
			_, servicesErr := os.Stat(filepath.Join(base, "services"+extension))
			if moduleErr == nil && (step.Args[1] == "split") != (servicesErr == nil) {
				return false, errors.New("existing module layout differs from requested layout")
			}
		}
		files = []string{"module" + extension}
	case "config":
		files = []string{"config" + extension}
	case "errors":
		files = []string{"errors" + extension}
	case "error":
		if runner.language == "go" {
			files = []string{filepath.Join("ports", "inbound", "error_"+strings.ReplaceAll(name, "-", "_")+extension)}
		} else {
			files = []string{filepath.Join("errors", name+extension)}
		}
	case "port":
		files = []string{filepath.Join("ports", step.Args[0], name+extension)}
	case "adapter":
		if runner.language == "typescript" {
			files = []string{filepath.Join("adapters", "outbound", name+extension)}
		} else {
			files = []string{filepath.Join("adapters", "outbound", name, name+extension)}
		}
	case "service":
		if runner.language == "go" {
			files = []string{filepath.Join("app", name+extension), filepath.Join("ports", "inbound", name+extension)}
		}
	case "http":
		if runner.language == "go" {
			files = []string{filepath.Join("adapters", "inbound", "httpapi", name+extension)}
		} else if len(step.Args) > 0 {
			files = []string{filepath.Join("adapters", "inbound", "http", name+extension)}
		}
	case "mcp":
		if runner.language == "go" || len(step.Args) > 0 {
			files = []string{filepath.Join("adapters", "inbound", "mcp", name+extension)}
		}
	}
	if len(files) > 0 {
		for _, relative := range files {
			if _, err := os.Stat(filepath.Join(base, relative)); err != nil {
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
	data, err := project.Operations(dir)
	if err != nil {
		return false, err
	}
	if err := json.Unmarshal(data, &operations); err != nil {
		return false, errors.New("invalid TypeScript Groot metadata")
	}
	for _, operation := range operations {
		if operation.Feature == feature && operation.Name == name &&
			(step.Kind == "service" || step.Kind == "http" && operation.HTTP || step.Kind == "mcp" && operation.MCP) {
			return true, nil
		}
	}
	return false, nil
}
