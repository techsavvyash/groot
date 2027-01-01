package cli

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"

	"github.com/techsavvyash/groot/internal/filetree"
	"github.com/techsavvyash/groot/internal/planning"
	"github.com/techsavvyash/groot/internal/project"
	"github.com/techsavvyash/groot/internal/toolkit"
)

type runtimeUpdate struct {
	Version         int             `json:"version"`
	ID              string          `json:"id"`
	ToolkitRevision string          `json:"toolkitRevision"`
	RuntimeABI      int             `json:"runtimeABI"`
	Files           []planning.Edit `json:"files"`
}

func runRuntime(args []string) error {
	if len(args) == 0 || args[0] != "update" {
		return errors.New(usage)
	}
	options, err := parsePlanOptions(args[1:])
	if err != nil {
		return err
	}
	if len(options.Args) != 0 || options.DryRun && options.Expect != "" {
		return errors.New(usage)
	}
	manifest, err := project.Load(".")
	if err != nil {
		return err
	}
	framework, err := toolkit.FindForLanguage("", manifest.Language)
	if err != nil {
		return err
	}
	root, err := os.OpenRoot(".")
	if err != nil {
		return err
	}
	defer root.Close()
	if err := toolkit.VerifyBundle(root, manifest.Language); err != nil {
		return err
	}
	plan, err := updateRuntime(root, manifest, framework, options)
	if err != nil {
		return err
	}
	if options.JSON {
		return writeConfigJSON(plan)
	}
	if len(plan.Files) == 0 {
		fmt.Println("Pinned runtime is current")
		return nil
	}
	if options.DryRun {
		fmt.Println("Runtime update plan", plan.ID)
	} else {
		fmt.Println("Updated runtime to plan", plan.ID)
	}
	for _, file := range plan.Files {
		fmt.Printf("  %s %s\n", file.Action, file.Path)
	}
	if manifest.Language == "typescript" && !options.DryRun {
		fmt.Println("Run npm ci to refresh the installed runtime and dependencies")
	}
	return nil
}

func updateRuntime(root *os.Root, manifest project.Manifest, framework string, options planOptions) (runtimeUpdate, error) {
	plan := runtimeUpdate{Version: 1, ToolkitRevision: toolkit.CurrentRevision(), RuntimeABI: toolkit.RuntimeABI, Files: []planning.Edit{}}
	workspace, before, err := stageProject(root, manifest.Config.Directory)
	if err != nil {
		return plan, err
	}
	defer workspace.Close()
	stage := workspace.Dir
	if err := toolkit.ReplaceInStage(stage, framework, manifest.Language); err != nil {
		return plan, err
	}
	if err := validateRuntimeStage(stage, manifest.Language); err != nil {
		return plan, err
	}
	temp, err := os.OpenRoot(stage)
	if err != nil {
		return plan, err
	}
	defer temp.Close()
	after, err := planning.Inventory(temp, manifest.Config.Directory)
	if err != nil {
		return plan, err
	}
	var changes []filetree.Change
	keys := map[string]bool{}
	for path := range before {
		keys[path] = true
	}
	for path := range after {
		keys[path] = true
	}
	source := sha256.New()
	for _, path := range slices.Sorted(maps.Keys(keys)) {
		old, next := before[path], after[path]
		if old.Exists() {
			fmt.Fprintf(source, "%s\x00%s\n", path, contentSHA(old.Data))
		}
		if old.Equal(next) {
			continue
		}
		if !runtimeUpdateTarget(path, manifest.Language) {
			return plan, fmt.Errorf("runtime staging changed unrelated path %s", path)
		}
		edit := planning.Edit{Path: filepath.ToSlash(path), Action: "update"}
		if old.Exists() {
			edit.BeforeSHA256 = contentSHA(old.Data)
		} else {
			edit.Action = "create"
		}
		if next.Exists() {
			edit.AfterSHA256 = contentSHA(next.Data)
		} else {
			edit.Action = "delete"
		}
		plan.Files = append(plan.Files, edit)
		changes = append(changes, filetree.Change{Path: path, Old: old, New: next})
	}
	data, err := json.Marshal(plan)
	if err != nil {
		return plan, err
	}
	plan.ID = contentSHA(append(data, source.Sum(nil)...))
	if options.DryRun {
		return plan, nil
	}
	if options.Expect != "" && options.Expect != plan.ID {
		return plan, errors.New("runtime update plan differs from --expect")
	}
	current, err := planning.Inventory(root, manifest.Config.Directory)
	if err != nil {
		return plan, err
	}
	if len(current) != len(before) {
		return plan, errors.New("project changed while planning runtime update")
	}
	for path, old := range before {
		if !old.Equal(current[path]) {
			return plan, fmt.Errorf("%s changed while planning runtime update", path)
		}
	}
	return plan, filetree.Apply(root, changes)
}

func runtimeUpdateTarget(path, language string) bool {
	if strings.HasPrefix(filepath.ToSlash(path), toolkit.BundleDir+"/") {
		return true
	}
	if language == "go" {
		return path == "go.mod" || path == "go.sum"
	}
	return path == "package.json" || path == "package-lock.json"
}

func validateRuntimeStage(dir, language string) error {
	commands := [][]string{{"go", "mod", "tidy"}, {"go", "build", "./..."}}
	if language == "typescript" {
		commands = [][]string{{"npm", "install", "--package-lock-only", "--ignore-scripts", "--no-audit", "--no-fund"}, {"npm", "ci", "--ignore-scripts", "--no-audit", "--no-fund"}, {"node", "node_modules/typescript/bin/tsc", "--noEmit"}}
	}
	for _, args := range commands {
		command := exec.Command(args[0], args[1:]...)
		command.Dir = dir
		command.Env = append(os.Environ(), "GOWORK=off")
		if output, err := command.CombinedOutput(); err != nil {
			return fmt.Errorf("runtime update validation failed (%s): %w\n%s", args[0], err, strings.TrimSpace(string(output)))
		}
	}
	return nil
}

func contentSHA(data []byte) string {
	hash := sha256.Sum256(data)
	return hex.EncodeToString(hash[:])
}
