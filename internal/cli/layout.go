package cli

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"

	"github.com/techsavvyash/groot/internal/filetree"
	"github.com/techsavvyash/groot/internal/project"
)

type layoutChange struct {
	Action string `json:"action"`
	Path   string `json:"path"`
}

func runLayout(command string, args []string) error {
	help := `Usage: groot clean [--dry-run] [--json]

Remove only .groot/tmp/ in the current project, including local observations.
Keep generator state, pinned runtimes, config, dependencies and dist/.`
	if command == "migrate" {
		help = `Usage: groot project migrate [--dry-run] [--json]

Merge the project's settings and plan into groot.yaml and consolidate
generator records in .groot/state.json. Database schemas are unaffected.`
	}
	help += "\n\nStop groot dev first. Use --dry-run to preview paths and --json for machine-readable output."
	var dryRun, asJSON bool
	for _, arg := range args {
		switch arg {
		case "--help", "-h":
			fmt.Println(help)
			return nil
		case "--dry-run":
			dryRun = true
		case "--json":
			asJSON = true
		default:
			return errors.New(help)
		}
	}
	unlock, err := lockLayout(".", true)
	if err != nil {
		return err
	}
	defer unlock()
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
		found, err := cleanTemporary(root, manifest, dryRun)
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
		if !dryRun {
			if err := filetree.Apply(root, changes); err != nil {
				return err
			}
		}
	}
	if asJSON {
		return writeConfigJSON(struct {
			Project string         `json:"project"`
			DryRun  bool           `json:"dryRun"`
			Files   []layoutChange `json:"files"`
		}{manifest.Name, dryRun, files})
	}
	if len(files) == 0 {
		fmt.Println("No changes needed")
		return nil
	}
	if dryRun {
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
		if err := protectConfig(tmp, directory); err != nil {
			return false, err
		}
	}
	if dryRun {
		return true, nil
	}
	return true, root.RemoveAll(project.TempPath)
}

// Find the closest existing ancestor before comparing file identity. This
// catches symlinks, case aliases and partially created paths such as tmp/settings.
func protectConfig(tmp os.FileInfo, directory string) error {
	dir, err := filepath.Abs(directory)
	if err != nil {
		return err
	}
	for {
		resolved, err := filepath.EvalSymlinks(dir)
		if err == nil {
			dir = resolved
			break
		}
		if !errors.Is(err, os.ErrNotExist) || filepath.Dir(dir) == dir {
			return err
		}
		dir = filepath.Dir(dir)
	}
	for ; ; dir = filepath.Dir(dir) {
		info, err := os.Stat(dir)
		if err != nil {
			return err
		}
		if os.SameFile(info, tmp) {
			return errors.New("refusing to clean a configuration directory under .groot/tmp")
		}
		if dir == filepath.Dir(dir) {
			return nil
		}
	}
}
