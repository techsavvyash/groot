// Package cli parses Groot commands and renders diagnostics.
package cli

import (
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strconv"

	backend "github.com/techsavvyash/groot/backends/go"
	generators "github.com/techsavvyash/groot/backends/go/generators"
	"github.com/techsavvyash/groot/internal/ir"
	"github.com/techsavvyash/groot/internal/planning"
	"github.com/techsavvyash/groot/internal/project"
	"github.com/techsavvyash/groot/internal/toolkit"
)

const usage = `Usage:
  groot templates [--json]
  groot project migrate [--dry-run] [--json]
  groot clean [--dry-run] [--json]
  groot new [--lang go|typescript] [--template NAME] [--framework dir] [--module path] [--pin-runtime] name
  groot generate service feature/name [--requires PORT[,PORT]]
  groot generate http feature/name [--uses PORT[,PORT]] [--controller NAME] [--method METHOD] [--path PATH]
  groot generate mcp feature/name [--uses PORT[,PORT]] [--controller NAME] [--name TOOL]
  groot generate module FEATURE [--layout compact|split]
  groot generate port inbound feature/name [--implementation SERVICE]
  groot generate port outbound feature/name
  groot generate adapter outbound feature/name --implements PORT[,PORT] [--bind] [--driver postgres]
  groot generate adapter outbound feature/name --family NAME [--implements PORT[,PORT]] [--default] [--driver postgres]
  groot generate config FEATURE
  groot generate errors FEATURE
  groot generate error FEATURE/name --kind invalid|not_found|conflict|precondition_failed|unavailable [--detail name:type]...
  groot generate ... --dry-run [--json]
  groot refactor module FEATURE --layout compact|split
  groot plan [groot.yaml] [--lang go|typescript] [--project NAME] [--module PATH] [--json]
  groot apply [groot.yaml] [--lang go|typescript] [--project NAME] [--module PATH] [--expect ID] [--json]
  groot inspect [--ir-version 1.0|2.0 | --full] [--env ENV] [--json]
  groot inspect module|service|provider|providers|workflow|errors|config [ID] [--json]
  groot inspect service ID --live [--json]
  groot inspect providers [--env ENV] [--json]
  groot explain GRTNNN [--json]
  groot graph [workflow ID] [--json|--mermaid] [--env ENV]
  groot impact [application|port] ID
  groot context ID
  groot diff [--workspace] --base FILE_OR_GITREF [--json] [--fail-on breaking]
  groot workspace inspect|graph|check
  groot workspace impact SERVICE[/ID] [--json]
  groot storage check [ID]
  groot migrate plan|status|verify [--schema NAME] [--json]
  groot migrate apply [--schema NAME] [--expect ID] [--allow-destructive] [--json]
  groot routes [--env ENV] [--json]
  groot openapi [--env ENV] [--json]
  groot mcp tools|export [--env ENV] [--json]
  groot contracts export|check [--json]
  groot wire
  groot check [--json]
  groot access heimdall [--json]
  groot access heimdall --check FILE [--manifest FILE] [--json]
  groot test [--provider FAMILY=CANDIDATE | --all-providers]
  groot config list|schema|sync|validate|explain KEY|diff ENV ENV [--json] [--env ENV]
  groot dev [--transport http|mcp|http,mcp] [--mcp-mode http|stdio]
  groot run [--transport http|mcp|http,mcp] [--mcp-mode http|stdio]
  groot build [--provider MODULE/FAMILY=CANDIDATE ...]
  groot version [--json]
  groot upgrade [--check | --dry-run] [--json]
  groot doctor [--json]
  groot runtime update [--dry-run] [--expect ID] [--json]`

func Run(args []string) error {
	if len(args) == 0 {
		return errors.New(usage)
	}
	switch args[0] {
	case "clean", "project", "dev", "run", "routes", "openapi", "tools", "mcp", "contracts", "test", "check", "doctor", "inspect", "build", "wire", "plan", "apply", "generate", "refactor", "runtime":
		unlock, err := lockLayout(".", args[0] == "clean" || args[0] == "project")
		if err != nil {
			return err
		}
		defer unlock()
	}
	switch args[0] {
	case "clean":
		return runLayout("clean", args[1:])
	case "project":
		if len(args) < 2 || args[1] != "migrate" {
			return errors.New(usage)
		}
		return runLayout("migrate", args[2:])
	case "help", "--help", "-h":
		fmt.Println(usage)
		return nil
	case "runtime":
		return runRuntime(args[1:])
	case "new":
		return newProject(args[1:])
	case "templates":
		return listTemplates(args[1:])
	case "version":
		return runVersion(args[1:])
	case "upgrade":
		return runUpgrade(args[1:])
	case "doctor":
		return runDoctor(args[1:])
	case "config":
		return runConfig(args[1:])
	case "access":
		return runAccess(args[1:])
	case "generate":
		return runGeneration(args[1:])
	case "refactor":
		return refactorProject(args[1:])
	case "plan", "apply":
		return runPlanCommand(args[0], args[1:])
	case "routes", "openapi", "tools", "mcp", "contracts":
		return runContract(args[0], args[1:])
	case "migrate":
		return runMigration(args[1:])
	case "storage":
		if len(args) > 1 && args[1] == "migrate" {
			return runMigration(args[2:])
		}
		return runQuery(args[0], args[1:])
	case "graph", "impact", "context", "workspace":
		return runQuery(args[0], args[1:])
	case "explain":
		return explainRule(args[1:])
	case "diff":
		return runModelDiff(args[1:])
	case "inspect":
		if handled, err := inspectSection(args[1:]); handled {
			return err
		}
		options, err := parseInspect(args[1:])
		if err != nil {
			return err
		}
		if options.version == "2.0" {
			return inspectFull(options.env)
		}
		app, err := inspectProject()
		if err != nil {
			return err
		}
		if options.json {
			enc := json.NewEncoder(os.Stdout)
			enc.SetIndent("", "  ")
			return enc.Encode(app)
		}
		if len(app.Modules) == 0 {
			message := "No explicit module declarations found."
			if app.Language == "go" {
				message += " Legacy Wire sets are not included."
			}
			fmt.Println(message)
		}
		for _, mod := range app.Modules {
			fmt.Println(mod.ID)
			for _, p := range mod.Providers {
				fmt.Printf("  %s (%s) %s:%d\n", p.ID, p.Scope, p.Source.File, p.Source.Line)
				for _, port := range p.Ports {
					fmt.Println("    ", port)
				}
			}
		}
		return nil
	case "test":
		options, err := parseTests(args[1:])
		if err != nil {
			return err
		}
		manifest, err := project.Load(".")
		if err != nil {
			return err
		}
		if err := verifyPinnedRuntime(manifest); err != nil {
			return err
		}
		if err := checkStartupInputs(manifest.Language, false); err != nil {
			return err
		}
		evidence, err := modelEvidence{}.checkAuthoredModel(".", manifest.Language)
		if err != nil {
			return err
		}
		if manifest.Language == "go" {
			err = verify(false, false)
		} else {
			err = checkTypeScript(false, manifest, evidence)
		}
		if err != nil {
			return err
		}
		return runTests(manifest, options)
	case "check", "wire", "dev", "run", "build":
		asJSON := args[0] == "check" && len(args) == 2 && args[1] == "--json"
		var launch launchOptions
		var selected map[string]string
		if args[0] == "build" {
			options, err := parseProviders(args[1:], false)
			if err != nil {
				return err
			}
			selected = options.selected
		} else if args[0] == "run" || args[0] == "dev" {
			var err error
			launch, err = parseLaunch(args[1:])
			if err != nil {
				return err
			}
		} else if !asJSON && len(args) != 1 {
			return errors.New(usage)
		}
		manifest, err := project.Load(".")
		if err != nil {
			return err
		}
		if args[0] == "dev" {
			return runDev(manifest, launch)
		}
		if err := verifyPinnedRuntime(manifest); err != nil {
			if asJSON {
				if encodeErr := writeConfigJSON([]map[string]string{{"rule": "GRT100", "remediation": err.Error()}}); encodeErr != nil {
					return encodeErr
				}
			}
			return err
		}
		var evidence modelEvidence
		if args[0] != "wire" {
			if err := checkStartupInputs(manifest.Language, asJSON); err != nil {
				return err
			}
			// Report authored errors first even when the backend cannot
			// produce the combined contract and source projection.
			reviewed, contractErr := reviewTrackedTypeScript(manifest)
			evidence, err = reviewed.checkAuthoredModel(".", manifest.Language)
			if err != nil {
				if asJSON {
					if encodeErr := writeConfigJSON([]map[string]string{{"rule": "GRT301", "remediation": err.Error()}}); encodeErr != nil {
						return encodeErr
					}
				}
				return err
			}
			if evidence.review == nil && contractErr == nil {
				contractErr = checkTrackedContracts(manifest)
			}
			if contractErr != nil {
				if asJSON {
					if outputErr := writeConfigJSON([]map[string]string{{"rule": "GRT401", "remediation": contractErr.Error()}}); outputErr != nil {
						return outputErr
					}
				}
				return contractErr
			}
		}
		if launch.selected {
			if evidence.full == nil {
				evidence, err = evidence.withFullModel(".")
				if err != nil {
					return err
				}
			}
			if err := launch.validateHosts(evidence.full); err != nil {
				return err
			}
		}
		if manifest.Language == "typescript" {
			if args[0] == "build" {
				if err := checkTypeScript(false, manifest, evidence); err != nil {
					return err
				}
				return packageProject(manifest, selected)
			}
			return runTypeScript(args[0], asJSON, manifest, launch, evidence)
		}
		update := args[0] == "wire"
		if err := verify(update, asJSON); err != nil {
			return err
		}
		switch args[0] {
		case "build":
			return packageProject(manifest, selected)
		case "run":
			return backend.Serve(launch.environment(manifest)...)
		default:
			return nil
		}
	default:
		return errors.New(usage)
	}
}

func generateProject(step planning.Step) error {
	manifest, err := project.Load(".")
	if err != nil {
		return err
	}
	if manifest.Language == "typescript" {
		root, err := typeScriptFramework("")
		if err != nil {
			return err
		}
		args := append([]string{typeScriptScript(root, "scaffold")}, nativeGenerationArgs(step)...)
		return runNativeCommand(".", "node", args...)
	}
	return generators.GenerateAt(".", step.Kind, step.Target, step.Args...)
}

func nativeGenerationArgs(step planning.Step) []string {
	if step.Kind == "port" || step.Kind == "adapter" {
		return append([]string{"generate", step.Kind, step.Args[0], step.Target}, step.Args[1:]...)
	}
	return append([]string{"generate", step.Kind, step.Target}, step.Args...)
}

func refactorProject(args []string) error {
	if len(args) != 4 || args[0] != "module" || args[2] != "--layout" {
		return errors.New(usage)
	}
	if err := planning.ValidateStep(planning.Step{Kind: "module", Target: args[1], Args: args[2:]}); err != nil {
		return err
	}
	manifest, err := project.Load(".")
	if err != nil {
		return err
	}
	if manifest.Language == "typescript" {
		root, err := typeScriptFramework("")
		if err != nil {
			return err
		}
		command := append([]string{typeScriptScript(root, "scaffold"), "refactor"}, args...)
		return runNativeCommand(".", "node", command...)
	}
	return generators.RefactorAt(".", args[0], args[1], args[2:]...)
}

func newProject(args []string) error {
	options, err := parseNew(args)
	if errors.Is(err, flag.ErrHelp) {
		return nil
	}
	if err != nil {
		return err
	}
	pin := options.pinRuntime || options.framework == "" && os.Getenv("GROOT_FRAMEWORK") == ""
	if options.language == "typescript" && options.module != "" {
		return errors.New("--module applies to Go projects")
	}
	if options.language != "go" && options.language != "typescript" {
		return fmt.Errorf("unsupported language %q (use go or typescript)", options.language)
	}
	if !applicationDirectory.MatchString(options.name) {
		return errors.New("project name must be lower-case kebab-case")
	}
	framework, err := toolkit.FindForLanguage(options.framework, options.language)
	if err != nil {
		return err
	}
	if options.template != "" {
		app := planning.Application{Name: options.name, Language: options.language, Module: options.module, Template: options.template}
		if err := stageNewProject(".", options.name, func(parent string) error {
			return prepareTemplate(parent, framework, app, false)
		}); err != nil {
			return err
		}
		fmt.Printf("Created %s (%s) from %s. Run cd %s && groot dev\n", options.name, options.language, options.template, options.name)
		return nil
	}
	create := func(parent string) error { return createProject(parent, options, framework, pin) }
	if pin && (runtime.GOOS == "linux" || runtime.GOOS == "darwin") {
		return stageNewProject(".", options.name, create)
	}
	return create(".")
}

func createProject(parent string, options newOptions, framework string, pin bool) error {
	dir := filepath.Join(parent, options.name)
	var err error
	switch options.language {
	case "go":
		err = backend.NewAt(parent, options.name, options.module, framework)
		if err == nil && pin {
			err = toolkit.Vendor(dir, framework, "go")
		}
	case "typescript":
		err = newTypeScriptProject(parent, options.name, framework, pin)
	}
	if err != nil {
		return err
	}
	if pin {
		if err := verifyNewProjectBundle(dir, options.language); err != nil {
			return err
		}
	}
	if err := project.Scaffold(dir, project.Default(options.name, options.language)); err != nil {
		return err
	}
	if options.language == "go" {
		return seedWireLedger(dir)
	}
	return nil
}

type newOptions struct {
	name, language, framework, module, template string
	pinRuntime                                  bool
}

func parseNew(args []string) (newOptions, error) {
	var options newOptions
	flags := flag.NewFlagSet("new", flag.ContinueOnError)
	flags.StringVar(&options.language, "lang", "go", "project language (go or typescript)")
	flags.StringVar(&options.framework, "framework", "", "path to local Groot checkout")
	flags.StringVar(&options.module, "module", "", "Go module path")
	flags.Func("template", "starter name from groot templates", func(name string) error {
		if !applicationDirectory.MatchString(name) || len(name) > 64 || options.template != "" {
			return errors.New("expected one lowercase template name")
		}
		options.template = name
		return nil
	})
	flags.BoolVar(&options.pinRuntime, "pin-runtime", false, "vendor the selected Groot runtime toolkit")
	if err := flags.Parse(args); err != nil {
		return options, err
	}
	if flags.NArg() == 0 {
		return options, errors.New(usage)
	}
	options.name = flags.Arg(0)
	if err := flags.Parse(flags.Args()[1:]); err != nil {
		return options, err
	}
	if flags.NArg() != 0 {
		return options, errors.New(usage)
	}
	return options, nil
}

func inspectProject() (ir.Application, error) {
	manifest, err := project.Load(".")
	if err != nil {
		return ir.Application{}, err
	}
	if manifest.Language == "typescript" {
		return inspectTypeScript()
	}
	return backend.Inspect(".")
}

func verify(update, asJSON bool) error {
	diagnostics := wireDiagnostics(update)
	if asJSON {
		if err := json.NewEncoder(os.Stdout).Encode(diagnostics); err != nil {
			return err
		}
	} else {
		for _, d := range diagnostics {
			if d.Line == 0 {
				fmt.Fprintln(os.Stderr, d.Rule, d.Remediation)
			} else {
				fmt.Fprintln(os.Stderr, d)
			}
		}
	}
	if len(diagnostics) > 0 {
		return fmt.Errorf("groot checks failed (%d)", len(diagnostics))
	}
	return nil
}

// runtimeEnvironment gives both native hosts the active project settings. An
// explicit deployment override takes precedence over a project default.
func runtimeEnvironment(manifest project.Manifest) []string {
	env := os.Environ()
	defaults := []struct{ name, value string }{
		{"GROOT_HTTP_ENABLED", strconv.FormatBool(manifest.Transports.HTTP.Enabled)},
		{"GROOT_MCP_ENABLED", strconv.FormatBool(manifest.Transports.MCP.Enabled)},
		{"GROOT_CONFIG_DIRECTORY", manifest.Config.Directory},
	}
	for _, setting := range defaults {
		if _, found := os.LookupEnv(setting.name); !found {
			env = append(env, setting.name+"="+setting.value)
		}
	}
	return env
}

func verifyPinnedRuntime(manifest project.Manifest) error {
	root, err := os.OpenRoot(".")
	if err != nil {
		return err
	}
	defer root.Close()
	return toolkit.VerifyBundle(root, manifest.Language)
}
