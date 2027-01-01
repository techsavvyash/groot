package cli

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"

	"github.com/techsavvyash/groot/internal/filetree"
	"github.com/techsavvyash/groot/internal/planning"
	"github.com/techsavvyash/groot/internal/project"
)

type layoutChange struct {
	Action string `json:"action"`
	Path   string `json:"path"`
}

func runLayout(command string, args []string) error {
	opts, err := parsePlanOptions(args)
	if err != nil {
		return err
	}
	if len(opts.Args) != 0 || opts.Expect != "" || opts.Target != (planning.Application{}) {
		return errors.New(usage)
	}
	root, err := os.OpenRoot(".")
	if err != nil {
		return err
	}
	defer root.Close()
	profile, err := filetree.Read(root, "groot.yaml")
	if err != nil {
		return err
	}
	if !profile.Exists() {
		return errors.New("run from the Groot project directory containing groot.yaml")
	}
	manifest, plan, err := project.ParseDocument(profile.Data)
	if err != nil {
		return fmt.Errorf("groot.yaml: %w", err)
	}

	files := []layoutChange{}
	if command == "clean" {
		found, err := cleanTemporary(root, manifest, opts.DryRun)
		if err != nil {
			return err
		}
		if found {
			files = append(files, layoutChange{"remove", project.TempPath + "/"})
		}
	} else {
		changes, err := projectMigration(root, profile, manifest, plan)
		if err != nil {
			return err
		}
		for _, change := range changes {
			action := "update"
			if !change.New.Exists() {
				action = "remove"
			} else if !change.Old.Exists() {
				action = "create"
			}
			files = append(files, layoutChange{action, filepath.ToSlash(change.Path)})
		}
		if !opts.DryRun {
			if err := filetree.Apply(root, changes); err != nil {
				return err
			}
		}
	}
	if opts.JSON {
		return writeConfigJSON(struct {
			Project string         `json:"project"`
			DryRun  bool           `json:"dryRun"`
			Files   []layoutChange `json:"files"`
		}{manifest.Name, opts.DryRun, files})
	}
	if len(files) == 0 {
		fmt.Println("No changes needed")
		return nil
	}
	if opts.DryRun {
		fmt.Println("Dry run")
	}
	for _, file := range files {
		fmt.Printf("  %s %s\n", file.Action, file.Path)
	}
	return nil
}

func cleanTemporary(root *os.Root, manifest project.Manifest, dryRun bool) (bool, error) {
	if err := filetree.CheckDirectory(root, project.TempPath); err != nil {
		return false, err
	}
	tmp, err := root.Lstat(project.TempPath)
	if errors.Is(err, os.ErrNotExist) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	for _, directory := range []string{manifest.Config.Directory, os.Getenv("GROOT_CONFIG_DIRECTORY")} {
		if directory == "" {
			continue
		}
		if !filepath.IsAbs(directory) {
			directory = filepath.Join(root.Name(), directory)
		}
		absolute, err := filepath.Abs(directory)
		if err != nil {
			return false, err
		}
		// Compare directory identity, including configured symlinks, case
		// aliases and partially created directories such as tmp/settings.
		for dir := absolute; ; dir = filepath.Dir(dir) {
			resolved, err := filepath.EvalSymlinks(dir)
			if err == nil {
				for parent := resolved; ; parent = filepath.Dir(parent) {
					info, err := os.Stat(parent)
					if err != nil {
						return false, err
					}
					if os.SameFile(info, tmp) {
						return false, errors.New("refusing to clean a configuration directory under .groot/tmp")
					}
					if parent == filepath.Dir(parent) {
						break
					}
				}
				break
			}
			if !errors.Is(err, os.ErrNotExist) || filepath.Dir(dir) == dir {
				return false, err
			}
		}
	}
	if dryRun {
		return true, nil
	}
	return true, root.RemoveAll(project.TempPath)
}
