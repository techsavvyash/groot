package cli

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"

	"github.com/techsavvyash/groot/internal/toolkit"
)

func stageNewProject(parent, name string, create func(string) error) error {
	root, err := os.OpenRoot(parent)
	if err != nil {
		return err
	}
	defer root.Close()
	if _, err := root.Lstat(name); err == nil {
		return fmt.Errorf("project target %s: %w", name, os.ErrExist)
	} else if !errors.Is(err, os.ErrNotExist) {
		return err
	}
	// A private staging directory on the destination filesystem lets both
	// native starters use the final project name before exclusive publication.
	stage, err := os.MkdirTemp(parent, ".groot-new-")
	if err != nil {
		return err
	}
	stageName := filepath.Base(stage)
	defer root.RemoveAll(stageName)
	if err := create(stage); err != nil {
		return err
	}
	if err := publishApplication(root, filepath.Join(stageName, name), name); err != nil {
		return fmt.Errorf("publish project %s: %w", name, err)
	}
	return nil
}

func verifyNewProjectBundle(dir, language string) error {
	root, err := os.OpenRoot(dir)
	if err != nil {
		return err
	}
	defer root.Close()
	if err := toolkit.VerifyBundle(root, language); err != nil {
		return fmt.Errorf("verify pinned runtime: %w", err)
	}
	return nil
}
