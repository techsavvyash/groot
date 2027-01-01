package cli

import (
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"regexp"
	"slices"

	"github.com/techsavvyash/groot/internal/filetree"
	"github.com/techsavvyash/groot/internal/planning"
	"github.com/techsavvyash/groot/internal/project"
	"github.com/techsavvyash/groot/internal/toolkit"
)

var typeScriptWireArtifacts = []string{"src/index.ts", "src/settings.ts", "src/bootstrap/composition.generated.ts"}

var generatedControllerPath = regexp.MustCompile(`^src/modules/[a-z][a-z0-9]*(-[a-z0-9]+)*/adapters/inbound/(http|mcp)/[a-z][a-z0-9]*(-[a-z0-9]+)*\.controller\.ts$`)
var generatedControllerHash = regexp.MustCompile(`^[0-9a-f]{64}$`)

// Controller re-exports become stale when a registration disappears. Only
// the original ledger can grant permission to modify these module files.
// An entry added by the candidate does not confer ownership.
func managedControllers(before, after map[string]filetree.File) ([]string, error) {
	previous, next := map[string]string{}, map[string]string{}
	state := filepath.FromSlash(project.StatePath)
	if before[state].Exists() || after[state].Exists() {
		var old project.State
		if before[state].Exists() {
			var err error
			old, err = project.DecodeState(before[state].Data, "typescript")
			if err != nil {
				return nil, err
			}
		}
		current, err := project.DecodeState(after[state].Data, "typescript")
		if err != nil {
			return nil, err
		}
		previous, next = old.GeneratedFiles, current.GeneratedFiles
		delete(old.SectionHashes, "operations")
		delete(current.SectionHashes, "operations")
		if !maps.Equal(old.SectionHashes, current.SectionHashes) {
			return nil, errors.New("TypeScript wiring modified non-operation metadata")
		}
		// Changes to the consolidated state may not confer ownership of
		// another file, even if the candidate did not change its bytes yet.
		names := maps.Clone(next)
		maps.Copy(names, previous)
		for _, name := range slices.Sorted(maps.Keys(names)) {
			if slices.Contains(typeScriptWireArtifacts, name) {
				file := after[filepath.FromSlash(name)]
				if !file.Exists() || wireDigest(file) != next[name] {
					return nil, fmt.Errorf("generated file does not match the candidate ledger: %s", name)
				}
			} else if previous[name] != next[name] && (previous[name] == "" || !generatedControllerPath.MatchString(name)) {
				return nil, fmt.Errorf("TypeScript wiring changed ownership of %s", name)
			}
		}
	} else {
		const ledger = project.LegacyGenerated
		if !before[ledger].Exists() {
			return nil, nil
		}
		if json.Unmarshal(before[ledger].Data, &previous) != nil || previous == nil || json.Unmarshal(after[ledger].Data, &next) != nil || next == nil {
			return nil, errors.New("invalid TypeScript generated-file ledger")
		}
	}
	var controllers []string
	for _, name := range slices.Sorted(maps.Keys(previous)) {
		if !generatedControllerPath.MatchString(name) {
			continue
		}
		path := filepath.FromSlash(name)
		old, candidate := before[path], after[path]
		if old.Equal(candidate) && previous[name] == next[name] {
			// Controllers can contain hand edits. A revision that leaves
			// both the file and its ownership unchanged need not adopt it.
			continue
		}
		if !generatedControllerHash.MatchString(previous[name]) || old.Exists() && wireDigest(old) != previous[name] {
			return nil, fmt.Errorf("generated controller modified: %s", name)
		}
		hash, tracked := next[name]
		if tracked != candidate.Exists() || tracked && hash != wireDigest(candidate) {
			return nil, fmt.Errorf("generated controller does not match the candidate ledger: %s", name)
		}
		controllers = append(controllers, name)
	}
	return controllers, nil
}

func managedTypeScriptWire(dir, framework, configDirectory string) error {
	root, err := os.OpenRoot(dir)
	if err != nil {
		return err
	}
	defer root.Close()
	workspace, before, err := stageProject(root, configDirectory)
	if err != nil {
		return err
	}
	defer workspace.Close()
	stage := workspace.Dir
	absolute, err := filepath.Abs(dir)
	if err != nil {
		return err
	}
	// The backend only reads installed dependencies. All source and generated
	// files, including the ownership ledger, are private to the stage.
	if err := os.Symlink(filepath.Join(absolute, "node_modules"), filepath.Join(stage, "node_modules")); err != nil {
		return err
	}
	scaffold := typeScriptScript(framework, "scaffold")
	if err := runNativeCommand(stage, "node", scaffold, "wire"); err != nil {
		return err
	}
	if err := runNativeCommand(stage, "node", scaffold, "check-wire"); err != nil {
		return err
	}
	if err := checkAuthoredModelAt(stage, "typescript"); err != nil {
		return err
	}
	staged, err := os.OpenRoot(stage)
	if err != nil {
		return err
	}
	defer staged.Close()
	after, err := planning.Inventory(staged, configDirectory)
	if err != nil {
		return err
	}
	changes, err := typeScriptWireChanges(before, after)
	if err != nil {
		return err
	}
	current, err := planning.Inventory(root, configDirectory)
	if err != nil {
		return err
	}
	if len(current) != len(before) {
		return errors.New("sources changed while generating TypeScript wiring")
	}
	for _, path := range slices.Sorted(maps.Keys(before)) {
		if !before[path].Equal(current[path]) {
			return fmt.Errorf("%s changed while generating TypeScript wiring", path)
		}
	}
	return filetree.Apply(root, changes)
}

// dev already owns an isolated candidate. Generate there and enforce the
// same ownership rules as wire. The mandatory check on that candidate verifies
// wiring, the authored model and contracts before compilation or promotion.
func checkTypeScriptDevCandidate(stage, executable string, run func(string, ...string) error) error {
	staged, err := os.OpenRoot(stage)
	if err != nil {
		return err
	}
	defer staged.Close()
	if err := toolkit.VerifyBundle(staged, "typescript"); err != nil {
		return err
	}
	framework, err := typeScriptFramework("")
	if err != nil {
		return err
	}
	// Deployment settings were excluded by stageProject. Include every
	// staged source and tracked contract even in mixed settings directories.
	before, err := planning.Inventory(staged, ".")
	if err != nil {
		return err
	}
	if err := run("node", typeScriptScript(framework, "scaffold"), "wire"); err != nil {
		return err
	}
	after, err := planning.Inventory(staged, ".")
	if err != nil {
		return err
	}
	if _, err = typeScriptWireChanges(before, after); err != nil {
		return err
	}
	if err := run(executable, "check"); err != nil {
		return err
	}
	// An npm typecheck hook is project code. A fresh inspection can read
	// new declarations but cannot certify that the new bytes were checked.
	checked, err := planning.Inventory(staged, ".")
	if err != nil {
		return err
	}
	for _, name := range slices.Sorted(maps.Keys(after)) {
		if devBuildInput(filepath.ToSlash(name)) && !after[name].Equal(checked[name]) {
			return fmt.Errorf("typecheck changed a checked input: %s; keep typecheck read-only", name)
		}
	}
	for _, name := range slices.Sorted(maps.Keys(checked)) {
		if devBuildInput(filepath.ToSlash(name)) && !after[name].Exists() {
			return fmt.Errorf("typecheck added an unchecked input: %s; keep typecheck read-only", name)
		}
	}
	return nil
}

func typeScriptWireChanges(before, after map[string]filetree.File) ([]filetree.Change, error) {
	artifacts := slices.Clone(typeScriptWireArtifacts)
	if before[project.LegacyGenerated].Exists() || before[".groot.json"].Exists() {
		artifacts = append(artifacts, ".groot.json", project.LegacyGenerated)
	} else {
		artifacts = append(artifacts, project.StatePath)
	}
	controllers, err := managedControllers(before, after)
	if err != nil {
		return nil, err
	}
	artifacts = append(artifacts, controllers...)
	allowed := make(map[string]bool, len(artifacts))
	changes := make([]filetree.Change, 0, len(artifacts))
	for _, path := range artifacts {
		path = filepath.FromSlash(path)
		allowed[path] = true
		next := after[path]
		if old := before[path]; !old.Equal(next) {
			changes = append(changes, filetree.Change{Path: path, Old: old, New: next})
		}
	}
	for _, path := range slices.Sorted(maps.Keys(before)) {
		if !allowed[path] && !before[path].Equal(after[path]) {
			return nil, fmt.Errorf("TypeScript wiring modified project source %s", path)
		}
	}
	for _, path := range slices.Sorted(maps.Keys(after)) {
		if !allowed[path] && !before[path].Exists() {
			return nil, fmt.Errorf("TypeScript wiring created unexpected file %s", path)
		}
	}
	return changes, nil
}
