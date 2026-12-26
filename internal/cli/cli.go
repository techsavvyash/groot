// Package cli parses Groot commands and renders diagnostics.
package cli

import (
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"os"

	backend "github.com/techsavvyash/groot/backends/go"
)

const usage = `Usage:
  groot new [--framework dir] [--module path] name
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
		flags := flag.NewFlagSet("new", flag.ContinueOnError)
		local := flags.String("framework", "", "path to local Groot checkout")
		path := flags.String("module", "", "Go module path")
		if err := flags.Parse(args[1:]); err != nil {
			if errors.Is(err, flag.ErrHelp) {
				return nil
			}
			return err
		}
		if flags.NArg() != 1 {
			return errors.New(usage)
		}
		return backend.New(flags.Arg(0), *path, *local)
	case "generate":
		if len(args) != 3 {
			return errors.New(usage)
		}
		return backend.Generate(args[1], args[2])
	case "inspect":
		if len(args) > 2 || (len(args) == 2 && args[1] != "--json") {
			return errors.New(usage)
		}
		if _, err := os.Stat("go.mod"); err != nil {
			return fmt.Errorf("inspect from a Go service root: %w", err)
		}
		app, err := backend.Inspect(".")
		if err != nil {
			return err
		}
		if len(args) == 2 {
			enc := json.NewEncoder(os.Stdout)
			enc.SetIndent("", "  ")
			return enc.Encode(app)
		}
		if len(app.Modules) == 0 {
			fmt.Println("No explicit module declarations found. Legacy Wire sets are not included.")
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
