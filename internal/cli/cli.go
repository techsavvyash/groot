// Package cli parses Groot commands and renders diagnostics.
package cli

import (
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"os"

	backend "github.com/techsavvyash/groot/backends/go"
	"github.com/techsavvyash/groot/internal/ir"
)

const usage = `Usage:
  groot new [--lang go|typescript] [--framework dir] [--module path] name
  groot generate service|http|mcp feature/name
  groot inspect [--json]
  groot wire
  groot check [--json]
  groot dev
  groot run
  groot build`

func Run(args []string) error {
	if len(args) == 0 {
		return errors.New(usage)
	}
	switch args[0] {
	case "help", "--help", "-h":
		fmt.Println(usage)
		return nil
	case "new":
		return newProject(args[1:])
	case "generate":
		if len(args) != 3 {
			return errors.New(usage)
		}
		if isTypeScriptProject() {
			return generateTypeScript(args[1], args[2])
		}
		return backend.Generate(args[1], args[2])
	case "inspect":
		if len(args) > 2 || (len(args) == 2 && args[1] != "--json") {
			return errors.New(usage)
		}
		app, err := inspectProject()
		if err != nil {
			return err
		}
		if len(args) == 2 {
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
	case "check", "wire", "dev", "run", "build":
		asJSON := args[0] == "check" && len(args) == 2 && args[1] == "--json"
		if !asJSON && len(args) != 1 {
			return errors.New(usage)
		}
		if isTypeScriptProject() {
			return runTypeScript(args[0], asJSON)
		}
		update := args[0] == "dev" || args[0] == "wire"
		if err := verify(update, asJSON); err != nil {
			return err
		}
		switch args[0] {
		case "build":
			return backend.Build("service")
		case "run", "dev":
			return backend.Serve()
		default:
			return nil
		}
	default:
		return errors.New(usage)
	}
}

func newProject(args []string) error {
	options, err := parseNew(args)
	if errors.Is(err, flag.ErrHelp) {
		return nil
	}
	if err != nil {
		return err
	}
	switch options.language {
	case "go":
		return backend.New(options.name, options.module, options.framework)
	case "typescript":
		if options.module != "" {
			return errors.New("--module applies to Go projects")
		}
		return newTypeScriptProject(options.name, options.framework)
	default:
		return fmt.Errorf("unsupported language %q (use go or typescript)", options.language)
	}
}

type newOptions struct {
	name, language, framework, module string
}

func parseNew(args []string) (newOptions, error) {
	var options newOptions
	flags := flag.NewFlagSet("new", flag.ContinueOnError)
	flags.StringVar(&options.language, "lang", "go", "project language (go or typescript)")
	flags.StringVar(&options.framework, "framework", "", "path to local Groot checkout")
	flags.StringVar(&options.module, "module", "", "Go module path")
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
	if isTypeScriptProject() {
		return inspectTypeScript()
	}
	if _, err := os.Stat("go.mod"); err != nil {
		return ir.Application{}, fmt.Errorf("inspect from a service root: %w", err)
	}
	return backend.Inspect(".")
}

func verify(update, asJSON bool) error {
	diagnostics := backend.Verify(update)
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
