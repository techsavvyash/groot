package cli

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"

	"github.com/techsavvyash/groot/internal/planning"
	"github.com/techsavvyash/groot/internal/starter"
	"github.com/techsavvyash/groot/internal/toolkit"
)

func listTemplates(args []string) error {
	if len(args) > 1 || len(args) == 1 && args[0] != "--json" {
		return errors.New("expected groot templates [--json]")
	}
	framework, err := toolkit.Find("")
	if err != nil {
		return err
	}
	templates, err := starter.List(framework)
	if err != nil {
		return err
	}
	if len(args) > 0 {
		return writeConfigJSON(templates)
	}
	for _, t := range templates {
		fmt.Printf("%s (%s)  %s\n", t.Name, strings.Join(t.Languages, ", "), t.Description)
	}
	return nil
}

// Progress belongs to interactive commands. Redirected output and protocol
// streams stay free of incidental messages.
func terminalProgress(format string, args ...any) {
	null, err := os.Stat(os.DevNull)
	if err != nil {
		return
	}
	for _, stream := range []*os.File{os.Stdout, os.Stderr} {
		info, err := stream.Stat()
		if err != nil || info.Mode()&os.ModeCharDevice == 0 || os.SameFile(info, null) {
			return
		}
	}
	fmt.Fprintf(os.Stderr, format+"\n", args...)
}

// A template is a real application. Keep the reviewed toolchain and bundle
// the selected runtimes, even when the source came from a local checkout.
func prepareTemplate(parent, framework string, app planning.Application, forPlan bool) error {
	dir := filepath.Join(parent, app.Name)
	if !forPlan {
		terminalProgress("Preparing %s from the %s template and installing %s dependencies…", app.Name, app.Template, app.Language)
	}
	if err := starter.Create(framework, app.Template, dir, app); err != nil {
		return err
	}
	if app.Language == "typescript" {
		if err := ensureTypeScriptRuntime(framework, "typescript", typeScriptRuntime); err != nil {
			return err
		}
		if err := ensureTypeScriptRuntime(framework, "typescript-storage", "@groot/typescript-storage"); err != nil {
			return err
		}
	}
	if err := toolkit.Vendor(dir, framework, app.Language); err != nil {
		return err
	}
	exe, err := os.Executable()
	if err != nil {
		return err
	}
	run := func(program string, args ...string) error {
		command := exec.Command(program, args...)
		command.Dir = dir
		command.Env = append(bootstrapEnvironment(), "GROOT_FRAMEWORK="+framework)
		if out, err := command.CombinedOutput(); err != nil {
			if program == exe {
				program = "groot"
			}
			return fmt.Errorf("prepare %s template: %s %s: %w\n%s", app.Template, program, strings.Join(args, " "), err, strings.TrimSpace(string(out)))
		}
		return nil
	}
	if app.Language == "go" {
		if err := run("go", "mod", "tidy"); err != nil {
			return err
		}
		if err := seedWireLedger(dir); err != nil {
			return err
		}
	} else {
		// npm converts the checkout's file dependencies to links into this
		// project's bundle while retaining the ordinary dependency lock. The
		// installer has usually just cached these packages. Permit cache misses.
		if err := run("npm", "install", "--include=dev", "--prefer-offline", "--ignore-scripts", "--no-audit", "--no-fund"); err != nil {
			return err
		}
	}
	if err := verifyNewProjectBundle(dir, app.Language); err != nil {
		return err
	}
	if !forPlan {
		terminalProgress("Generating provider and transport wiring…")
	}
	if err := run(exe, "wire"); err != nil {
		return err
	}
	// A plan can add more operations and settings. Its caller performs these
	// checks once, against the final project, before hashing or publishing it.
	if forPlan {
		return nil
	}
	terminalProgress("Checking configuration and architecture, then exporting OpenAPI and MCP contracts…")
	for _, args := range [][]string{{"config", "sync"}, {"check"}, {"contracts", "export"}} {
		if err := run(exe, args...); err != nil {
			return err
		}
	}
	return nil
}
