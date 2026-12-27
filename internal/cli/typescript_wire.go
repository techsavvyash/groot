package cli

import (
	"errors"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"slices"

	"github.com/techsavvyash/groot/internal/filetree"
	"github.com/techsavvyash/groot/internal/planning"
)

func managedTypeScriptWire(dir, framework, configDirectory string) error {
	root, err := os.OpenRoot(dir)
	if err != nil {
		return err
	}
	defer root.Close()
	stage, before, err := stageProject(dir, root, configDirectory)
	if err != nil {
		return err
	}
	defer os.RemoveAll(stage)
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
	artifacts := []string{
		".groot.json", ".groot-generated.json", "src/index.ts", "src/settings.ts",
		"src/bootstrap/composition.generated.ts",
	}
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
			return fmt.Errorf("TypeScript wiring modified project source %s", path)
		}
	}
	for _, path := range slices.Sorted(maps.Keys(after)) {
		if !allowed[path] && !before[path].Exists() {
			return fmt.Errorf("TypeScript wiring created unexpected file %s", path)
		}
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
