package planning

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"

	"github.com/techsavvyash/groot/internal/filetree"
	"github.com/techsavvyash/groot/internal/ir"
	"github.com/techsavvyash/groot/internal/project"
)

type Edit struct {
	Path         string `json:"path"`
	Action       string `json:"action"`
	BeforeSHA256 string `json:"beforeSha256,omitempty"`
	AfterSHA256  string `json:"afterSha256"`
}

type Plan struct {
	Version        int            `json:"version"`
	ID             string         `json:"id"`
	Project        string         `json:"project"`
	Language       string         `json:"language"`
	CreatesProject bool           `json:"createsProject,omitempty"`
	Steps          []Step         `json:"steps"`
	Before         ir.Application `json:"before"`
	After          ir.Application `json:"after"`
	SourceDigest   string         `json:"sourceDigest"`
	BeforeFacts    string         `json:"beforeFacts,omitempty"`
	AfterFacts     string         `json:"afterFacts,omitempty"`
	Files          []Edit         `json:"files"`
}

type FactRunner interface {
	ValidateIntent(dir string, steps []Step) (string, error)
}

type Runner interface {
	Inspect(dir string) (ir.Application, error)
	Generate(dir string, step Step) error
	Verify(dir string) error
	Exists(dir string, step Step) (bool, error)
}

// Prepare builds and verifies a plan out of tree. Apply publishes it only if
// the regenerated plan matches the expected identifier.
func Prepare(dir string, manifest project.Manifest, steps []Step, runner Runner, apply bool, expected string) (Plan, error) {
	var plan Plan
	for _, step := range steps {
		if err := ValidateStep(step); err != nil {
			return plan, err
		}
	}
	absolute, err := filepath.Abs(dir)
	if err != nil {
		return plan, err
	}
	root, err := os.OpenRoot(absolute)
	if err != nil {
		return plan, err
	}
	defer root.Close()

	// A sibling checkout preserves relative paths to local Go and npm packages.
	stageDir, err := os.MkdirTemp(filepath.Dir(absolute), ".groot-plan-")
	if err != nil {
		return plan, err
	}
	defer os.RemoveAll(stageDir)
	stage, err := os.OpenRoot(stageDir)
	if err != nil {
		return plan, err
	}
	defer stage.Close()
	before, err := Inventory(root, manifest.Config.Directory)
	if err != nil {
		return plan, err
	}
	for path, file := range before {
		if err := stage.MkdirAll(filepath.Dir(path), 0755); err != nil {
			return plan, err
		}
		if err := stage.WriteFile(path, file.Data, file.Mode.Perm()); err != nil {
			return plan, err
		}
	}
	if err := project.PreserveLegacyIdentity(stage, manifest); err != nil {
		return plan, err
	}
	storageDependency := false
	if manifest.Language == "typescript" {
		for _, step := range steps {
			if step.Kind != "adapter" || !slices.Contains(step.Args, "--driver") {
				continue
			}
			// A replay against an installed, existing driver only reads
			// dependencies. Avoid reinstalling them on every offline plan.
			exists, err := runner.Exists(stageDir, step)
			if err != nil {
				return plan, err
			}
			if info, err := root.Lstat("node_modules"); !exists || err != nil || !info.IsDir() {
				storageDependency = true
				break
			}
		}
	}
	if storageDependency {
		// npm can replace package directories in place. A dependency-changing
		// generator needs its own installation so a plan cannot mutate the app.
		cmd := exec.Command("npm", "ci", "--ignore-scripts", "--no-audit", "--no-fund")
		cmd.Dir = stageDir
		if output, err := cmd.CombinedOutput(); err != nil {
			return plan, fmt.Errorf("install staged TypeScript dependencies: %w\n%s", err, strings.TrimSpace(string(output)))
		}
	} else if manifest.Language == "typescript" {
		dependencies := filepath.Join(absolute, "node_modules")
		info, err := root.Lstat("node_modules")
		if err != nil && !errors.Is(err, os.ErrNotExist) {
			return plan, err
		}
		if info != nil {
			if !info.IsDir() {
				return plan, errors.New("node_modules must be a directory")
			}
			// Typechecking reads already installed modules. Build outputs and
			// generated source always stay in the staging tree.
			if err := os.Symlink(dependencies, filepath.Join(stageDir, "node_modules")); err != nil {
				return plan, err
			}
		}
	}
	plan = Plan{Version: 1, Project: manifest.Name, Language: manifest.Language, Steps: steps, Files: []Edit{}}
	sourceHash := sha256.New()
	for _, path := range slices.Sorted(maps.Keys(before)) {
		fmt.Fprintf(sourceHash, "%s\x00%s\n", filepath.ToSlash(path), digest(before[path].Data))
	}
	plan.SourceDigest = hex.EncodeToString(sourceHash.Sum(nil))
	plan.Before, err = runner.Inspect(stageDir)
	if err != nil {
		return plan, err
	}
	if facts, ok := runner.(FactRunner); ok {
		hash, err := facts.ValidateIntent(stageDir, nil)
		if err != nil {
			return plan, err
		}
		plan.BeforeFacts = hash
	}
	changed := false
	for _, step := range steps {
		exists, err := runner.Exists(stageDir, step)
		if err != nil {
			return plan, err
		}
		if exists {
			continue
		}
		if err := runner.Generate(stageDir, step); err != nil {
			return plan, err
		}
		if exists, err = runner.Exists(stageDir, step); err != nil || !exists {
			return plan, fmt.Errorf("generator did not produce %s %s", step.Kind, step.Target)
		}
		changed = true
	}
	if changed {
		if err := runner.Verify(stageDir); err != nil {
			return plan, err
		}
	}
	plan.After = plan.Before
	if changed {
		plan.After, err = runner.Inspect(stageDir)
		if err != nil {
			return plan, err
		}
	}
	if err := preserveGraph(plan.Before, plan.After, steps); err != nil {
		return plan, err
	}
	if facts, ok := runner.(FactRunner); ok {
		hash, err := facts.ValidateIntent(stageDir, steps)
		if err != nil {
			return plan, err
		}
		plan.AfterFacts = hash
	}
	if err := project.RemoveVerifiedLegacyIdentity(stageDir, manifest); err != nil {
		return plan, err
	}
	after, err := Inventory(stage, manifest.Config.Directory)
	if err != nil {
		return plan, err
	}
	for path := range before {
		if _, exists := after[path]; !exists {
			return plan, fmt.Errorf("generation removed %s", path)
		}
	}
	var changes []filetree.Change
	for path, next := range after {
		old := before[path]
		if !old.Equal(next) {
			changes = append(changes, filetree.Change{Path: path, Old: old, New: next})
		}
	}
	slices.SortFunc(changes, func(left, right filetree.Change) int {
		return strings.Compare(left.Path, right.Path)
	})
	for _, change := range changes {
		edit := Edit{Path: filepath.ToSlash(change.Path), Action: "create", AfterSHA256: digest(change.New.Data)}
		if change.Old.Exists() {
			edit.Action, edit.BeforeSHA256 = "update", digest(change.Old.Data)
		}
		plan.Files = append(plan.Files, edit)
	}
	payload, err := json.Marshal(plan)
	if err != nil {
		return plan, err
	}
	plan.ID = digest(payload)
	if apply {
		if expected != "" && expected != plan.ID {
			return plan, errors.New("plan identifier differs from --expect")
		}
		current, err := Inventory(root, manifest.Config.Directory)
		if err != nil {
			return plan, err
		}
		if len(current) != len(before) {
			return plan, errors.New("project files changed during planning")
		}
		for path, original := range before {
			if !original.Equal(current[path]) {
				return plan, fmt.Errorf("%s changed during planning", path)
			}
		}
		if err := filetree.Apply(root, changes); err != nil {
			return plan, err
		}
	}
	return plan, nil
}

func digest(data []byte) string {
	hash := sha256.Sum256(data)
	return hex.EncodeToString(hash[:])
}

func Inventory(root *os.Root, configDirectory string, exclude ...func(string) bool) (map[string]filetree.File, error) {
	files := map[string]filetree.File{}
	configDirectory = filepath.Clean(configDirectory)
	err := fs.WalkDir(root.FS(), ".", func(path string, entry fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if path == "." {
			return nil
		}
		name := entry.Name()
		if project.IsStagedLegacyIdentity(root, path) {
			return nil
		}
		if strings.HasPrefix(path, ".groot/") && path != ".groot/runtime" && !strings.HasPrefix(path, ".groot/runtime/") {
			if entry.IsDir() {
				return fs.SkipDir
			}
			return nil
		}
		if name == ".git" || name == "node_modules" || path == "dist" ||
			(name == "service" && path == name) || path == configDirectory ||
			slices.ContainsFunc(exclude, func(skip func(string) bool) bool { return skip(path) }) {
			if entry.IsDir() {
				return fs.SkipDir
			}
			return nil
		}
		if !entry.IsDir() && (name == ".env" || strings.HasPrefix(name, ".env.")) {
			return nil
		}
		if entry.IsDir() {
			return nil
		}
		file, err := filetree.Read(root, filepath.FromSlash(path))
		if err != nil {
			return err
		}
		if !file.Exists() {
			return fmt.Errorf("%s changed while reading project files", path)
		}
		files[filepath.FromSlash(path)] = file
		return nil
	})
	return files, err
}

// ServicePorts lists the inbound ports explicitly assigned to a provider.
// After an author narrows a generated port, the original service-named
// interface need not exist if all explicitly assigned ports are satisfied.
func ServicePorts(steps []Step, feature, provider string) []string {
	var ports []string
	for _, step := range steps {
		if step.Kind != "port" || len(step.Args) != 3 || step.Args[0] != "inbound" || step.Args[1] != "--implementation" {
			continue
		}
		module, name, _ := strings.Cut(step.Target, "/")
		if module != feature || step.Args[2] != provider {
			continue
		}
		ports = append(ports, "port:"+feature+"/inbound/"+symbols([]string{name}))
	}
	slices.Sort(ports)
	return ports
}

func preserveGraph(before, after ir.Application, steps []Step) error {
	type identity struct{ module, provider string }
	providers := map[identity]ir.Provider{}
	ports := map[string]bool{}
	for _, module := range after.Modules {
		for _, item := range module.Providers {
			providers[identity{module.ID, item.ID}] = item
			for _, port := range item.Ports {
				ports[port] = true
			}
		}
	}
	for _, module := range before.Modules {
		for _, item := range module.Providers {
			replacement, ok := providers[identity{module.ID, item.ID}]
			allowed := slices.Clone(item.Ports)
			feature := strings.TrimPrefix(module.ID, "module:")
			implementation := strings.TrimPrefix(item.ID, "provider:"+feature+"/")
			if before.Language == "typescript" {
				implementation = strings.TrimSuffix(implementation, "Service")
			}
			for _, id := range ServicePorts(steps, feature, implementation) {
				if !slices.Contains(allowed, id) {
					allowed = append(allowed, id)
				}
			}
			slices.Sort(allowed)
			if !ok || replacement.Constructor != item.Constructor || replacement.Scope != item.Scope ||
				!slices.Equal(replacement.Ports, allowed) {
				return fmt.Errorf("generation changed provider %s/%s", module.ID, item.ID)
			}
		}
	}
	for _, step := range steps {
		if step.Kind != "service" && step.Kind != "http" && step.Kind != "mcp" {
			continue
		}
		if step.Kind != "service" && slices.ContainsFunc(step.Args, func(arg string) bool {
			return arg == "--uses" || arg == "--using" || arg == "--ports"
		}) {
			continue
		}
		feature, operation, _ := strings.Cut(step.Target, "/")
		symbol := symbols([]string{operation})
		if step.Kind == "service" {
			explicit := ServicePorts(steps, feature, symbol)
			if len(explicit) > 0 && !slices.ContainsFunc(explicit, func(id string) bool { return !ports[id] }) {
				continue
			}
		}
		if !ports["port:"+feature+"/inbound/"+symbol] {
			return fmt.Errorf("provider graph is missing the inbound port for %s", step.Target)
		}
	}

	return nil
}
