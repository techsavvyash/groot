package cli

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"

	"github.com/techsavvyash/groot/internal/filetree"
	"github.com/techsavvyash/groot/internal/planning"
	"github.com/techsavvyash/groot/internal/project"
	"github.com/techsavvyash/groot/internal/toolkit"
	"golang.org/x/mod/modfile"
)

var applicationDirectory = regexp.MustCompile(`^[a-z][a-z0-9]*(?:-[a-z0-9]+)*$`)

func prepareApplicationPlan(root *os.Root, specPath string, reviewed filetree.File, spec planning.Spec, expected string, apply bool) (planning.Plan, error) {
	app := spec.Application
	if app == nil || !applicationDirectory.MatchString(app.Name) {
		return planning.Plan{}, errors.New("application name must identify one project directory")
	}
	executable, err := os.Executable()
	if err != nil {
		return planning.Plan{}, err
	}
	runner := planRunner{executable: executable, name: app.Name, language: app.Language}
	current, err := filetree.Read(root, "groot.yaml")
	if err != nil {
		return planning.Plan{}, err
	}
	if current.Exists() {
		// A copied groot.yaml in an empty directory can bootstrap a project.
		// In an existing project its embedded plan targets the project itself.
		existing := specPath != "groot.yaml"
		for _, path := range []string{"go.mod", "package.json", project.StatePath} {
			if _, err := root.Lstat(path); err == nil {
				existing = true
			} else if !errors.Is(err, os.ErrNotExist) {
				return planning.Plan{}, err
			}
		}
		if existing {
			return planExistingApplication(".", spec, runner, expected, apply)
		}
	}
	if entry, err := root.Lstat(app.Name); err == nil {
		if !entry.IsDir() {
			return planning.Plan{}, fmt.Errorf("application target %s already exists as a file or symbolic link", app.Name)
		}
		return planExistingApplication(app.Name, spec, runner, expected, apply)
	} else if !errors.Is(err, os.ErrNotExist) {
		return planning.Plan{}, err
	}
	if apply && expected == "" {
		return planning.Plan{}, errors.New("creating a project requires the reviewed plan ID with --expect")
	}

	parent, err := os.Getwd()
	if err != nil {
		return planning.Plan{}, err
	}
	stage, err := os.MkdirTemp(parent, ".groot-bootstrap-")
	if err != nil {
		return planning.Plan{}, err
	}
	defer os.RemoveAll(stage)
	if app.Template != "" {
		framework, err := toolkit.FindForLanguage("", app.Language)
		if err != nil {
			return planning.Plan{}, err
		}
		if err := prepareTemplate(stage, framework, *app, true); err != nil {
			return planning.Plan{}, err
		}
	} else {
		newArgs := []string{"new", app.Name, "--lang", app.Language, "--pin-runtime"}
		if app.Module != "" {
			newArgs = append(newArgs, "--module", app.Module)
		}
		if err := runBootstrapCLI(executable, stage, newArgs...); err != nil {
			return planning.Plan{}, err
		}
	}
	projectDir := filepath.Join(stage, app.Name)
	// Keep the reviewed settings and optional steps together in the new
	// project. Standalone version 1 inputs still work from a parent directory.
	profilePath := filepath.Join(projectDir, "groot.yaml")
	profile, err := os.ReadFile(profilePath)
	if err != nil {
		return planning.Plan{}, err
	}
	if _, plan, err := project.ParseDocument(reviewed.Data); err == nil && plan != nil {
		profile = reviewed.Data
	}
	intent, err := planning.WithTarget(reviewed.Data, *app)
	if err != nil {
		return planning.Plan{}, err
	}
	combined, err := project.WithPlan(profile, intent)
	if err != nil {
		return planning.Plan{}, err
	}
	manifest, err := project.ConfigureScaffold(projectDir, combined)
	if err != nil {
		return planning.Plan{}, err
	}
	lockPath := filepath.Join(projectDir, "package-lock.json")
	var initialLock []byte
	if app.Language == "typescript" {
		initialLock, err = os.ReadFile(lockPath)
		if err != nil {
			return planning.Plan{}, err
		}
	}
	plan, err := planning.Prepare(projectDir, manifest, spec.Steps, &runner, true, "")
	if err != nil {
		return planning.Plan{}, err
	}
	if err := runBootstrapCLI(executable, projectDir, "config", "sync"); err != nil {
		return planning.Plan{}, err
	}
	if app.Language == "typescript" {
		reviewedLock, err := os.ReadFile(lockPath)
		if err != nil {
			return planning.Plan{}, err
		}
		if !bytes.Equal(initialLock, reviewedLock) {
			// Native plan verification installs a changed lock in its own
			// checkout. Install it again in the project being published.
			cmd := exec.Command("npm", "ci", "--include=dev", "--ignore-scripts", "--no-audit", "--no-fund")
			cmd.Dir, cmd.Env = projectDir, bootstrapEnvironment()
			if output, err := cmd.CombinedOutput(); err != nil {
				return planning.Plan{}, fmt.Errorf("install reviewed TypeScript dependencies: %w\n%s", err, output)
			}
		}
	}
	if err := runBootstrapCLI(executable, projectDir, "check"); err != nil {
		return planning.Plan{}, err
	}
	if app.Template != "" {
		if err := runBootstrapCLI(executable, projectDir, "contracts", "export"); err != nil {
			return planning.Plan{}, err
		}
	}
	edits, err := listBootstrapFiles(projectDir)
	if err != nil {
		return planning.Plan{}, err
	}
	plan.CreatesProject = true
	plan.SourceDigest = bootstrapDigest(reviewed.Data)
	plan.Files = edits
	plan.ID = ""
	payload, err := json.Marshal(plan)
	if err != nil {
		return planning.Plan{}, err
	}
	plan.ID = bootstrapDigest(payload)
	if apply {
		if expected != plan.ID {
			return planning.Plan{}, errors.New("plan identifier differs from --expect")
		}
		reloaded, err := filetree.Read(root, specPath)
		if err != nil {
			return planning.Plan{}, err
		}
		if !reloaded.Equal(reviewed) {
			return planning.Plan{}, errors.New("application YAML changed during planning")
		}
		if err := publishApplication(root, filepath.Join(filepath.Base(stage), app.Name), app.Name); err != nil {
			return planning.Plan{}, fmt.Errorf("publish project %s: %w", app.Name, err)
		}
	}
	return plan, nil
}

func planExistingApplication(dir string, spec planning.Spec, runner planRunner, expected string, apply bool) (planning.Plan, error) {
	// A manifest in the parent can target an existing child project. Protect
	// the child's staging area from a concurrent clean or migration there.
	if dir != "." {
		unlock, err := lockLayout(dir, false)
		if err != nil {
			return planning.Plan{}, err
		}
		defer unlock()
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		return planning.Plan{}, err
	}
	defer root.Close()
	file, err := filetree.Read(root, "groot.yaml")
	if err != nil {
		return planning.Plan{}, err
	}
	if !file.Exists() {
		return planning.Plan{}, fmt.Errorf("application target %s already exists without groot.yaml", dir)
	}
	manifest, err := project.Load(dir)
	if err != nil {
		return planning.Plan{}, err
	}
	app := spec.Application
	if manifest.Name != app.Name || manifest.Language != app.Language {
		return planning.Plan{}, fmt.Errorf("existing project %s (%s) does not match application %s (%s)", manifest.Name, manifest.Language, app.Name, app.Language)
	}
	if app.Module != "" {
		module, err := filetree.Read(root, "go.mod")
		if err != nil {
			return planning.Plan{}, err
		}
		if modfile.ModulePath(module.Data) != app.Module {
			return planning.Plan{}, fmt.Errorf("existing Go module does not match application module %s", app.Module)
		}
	}
	return planning.Prepare(dir, manifest, spec.Steps, &runner, apply, expected)
}

func runBootstrapCLI(executable, dir string, args ...string) error {
	cmd := exec.Command(executable, args...)
	cmd.Dir, cmd.Env = dir, bootstrapEnvironment()
	if output, err := cmd.CombinedOutput(); err != nil {
		return fmt.Errorf("groot %s: %w\n%s", strings.Join(args, " "), err, output)
	}
	return nil
}

func bootstrapEnvironment() []string {
	env := []string{"GOWORK=off"}
	for _, item := range os.Environ() {
		if strings.HasPrefix(item, "GOWORK=") || strings.HasPrefix(item, "GROOT_") && !strings.HasPrefix(item, "GROOT_FRAMEWORK=") {
			continue
		}
		env = append(env, item)
	}
	return env
}

func listBootstrapFiles(dir string) ([]planning.Edit, error) {
	root, err := os.OpenRoot(dir)
	if err != nil {
		return nil, err
	}
	defer root.Close()
	edits := []planning.Edit{}
	err = fs.WalkDir(root.FS(), ".", func(path string, entry fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if entry.IsDir() {
			if path == "node_modules" || path == project.TempPath {
				return fs.SkipDir
			}
			return nil
		}
		file, err := filetree.Read(root, filepath.FromSlash(path))
		if err != nil {
			return err
		}
		if !file.Exists() {
			return fmt.Errorf("project file %s disappeared while planning", path)
		}
		edits = append(edits, planning.Edit{Path: path, Action: "create", AfterSHA256: bootstrapDigest(file.Data)})
		return nil
	})
	slices.SortFunc(edits, func(a, b planning.Edit) int { return strings.Compare(a.Path, b.Path) })
	return edits, err
}

func bootstrapDigest(data []byte) string {
	hash := sha256.Sum256(data)
	return hex.EncodeToString(hash[:])
}
