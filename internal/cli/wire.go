package cli

import (
	"bytes"
	"context"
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

	backend "github.com/techsavvyash/groot/backends/go"
	check "github.com/techsavvyash/groot/backends/go/analysis"
	"github.com/techsavvyash/groot/internal/filetree"
	"github.com/techsavvyash/groot/internal/planning"
	"github.com/techsavvyash/groot/internal/project"
)

const wireLedger = ".groot-wire.json"

var ownedWire = []string{"cmd/service/wire.go", "cmd/service/wire_gen.go"}

func wireDigest(file filetree.File) string {
	hash := sha256.Sum256(file.Data)
	return hex.EncodeToString(hash[:])
}

// Report missing owned outputs before model extraction. With no composition
// the model would otherwise blame the user's workflow or Go dependencies.
func checkWiringPresence(language string, asJSON bool) error {
	root, err := os.OpenRoot(".")
	if err != nil {
		return err
	}
	defer root.Close()
	ledger := wireLedger
	if language == "typescript" {
		ledger = ".groot-generated.json"
	}
	file, err := filetree.Read(root, ledger)
	if err != nil || !file.Exists() {
		return err
	}
	var outputs map[string]string
	if language == "go" {
		var record struct{ Files map[string]string }
		if json.Unmarshal(file.Data, &record) == nil {
			outputs = record.Files
		}
	} else {
		_ = json.Unmarshal(file.Data, &outputs)
	}
	for _, path := range slices.Sorted(maps.Keys(outputs)) {
		if language == "go" {
			if !slices.Contains(ownedWire, path) {
				continue
			}
		} else if path != ".groot.json" && path != "src/bootstrap/composition.generated.ts" &&
			path != "src/settings.ts" && path != "src/index.ts" && !generatedControllerPath.MatchString(path) {
			continue
		}
		if _, err := root.Lstat(filepath.FromSlash(path)); !errors.Is(err, os.ErrNotExist) {
			continue // The regular native checks handle invalid files and ledgers.
		}
		message := fmt.Sprintf("Missing generated file %s. Run groot wire to restore it.", path)
		if asJSON {
			if err := writeConfigJSON([]map[string]string{{"rule": "GRT201", "file": path, "remediation": message}}); err != nil {
				return err
			}
		}
		return fmt.Errorf("GRT201 %s", message)
	}
	return nil
}

func wireOwnership(root *os.Root) (map[string]filetree.File, filetree.File, error) {
	files := map[string]filetree.File{}
	ledger, err := filetree.Read(root, wireLedger)
	if err != nil {
		return nil, ledger, err
	}
	var manifest struct {
		Version int
		Files   map[string]string
	}
	if ledger.Exists() {
		if json.Unmarshal(ledger.Data, &manifest) != nil || manifest.Version != 1 || len(manifest.Files) != len(ownedWire) {
			return nil, ledger, errors.New("invalid Wire ownership ledger")
		}
	}
	for _, path := range ownedWire {
		file, err := filetree.Read(root, filepath.FromSlash(path))
		if err != nil {
			return nil, ledger, err
		}
		if ledger.Exists() {
			// An absent output can be recreated in a private stage. Never
			// accept a malformed ledger or replace an edited output.
			digest, err := hex.DecodeString(manifest.Files[path])
			if err != nil || len(digest) != sha256.Size {
				return nil, ledger, errors.New("invalid Wire ownership ledger")
			}
			if file.Exists() && manifest.Files[path] != wireDigest(file) {
				return nil, ledger, fmt.Errorf("generated Wire file modified: %s", path)
			}
		}
		files[path] = file
	}
	return files, ledger, nil
}

func wireImage(files map[string]filetree.File) filetree.File {
	hashes := map[string]string{}
	for path, file := range files {
		hashes[path] = wireDigest(file)
	}
	data, _ := json.MarshalIndent(struct {
		Version int               `json:"version"`
		Files   map[string]string `json:"files"`
	}{1, hashes}, "", "  ")
	return filetree.ExistingFile(append(data, '\n'), 0644)
}

func seedWireLedger(dir string) error {
	root, err := os.OpenRoot(dir)
	if err != nil {
		return err
	}
	defer root.Close()
	files, ledger, err := wireOwnership(root)
	if err != nil {
		return err
	}
	for _, file := range files {
		if !file.Exists() {
			return errors.New("missing freshly generated Wire file")
		}
	}
	return filetree.Apply(root, []filetree.Change{{Path: wireLedger, Old: ledger, New: wireImage(files)}})
}

func wireDiagnostics(update bool) []check.Diagnostic {
	if err := managedWire(".", update); err != nil {
		var failed diagnosticsError
		if errors.As(err, &failed) {
			return failed
		}
		return []check.Diagnostic{{Rule: "GRT201", File: "cmd/service/wire.go", Remediation: err.Error()}}
	}
	return []check.Diagnostic{}
}

type diagnosticsError []check.Diagnostic

func (diagnostics diagnosticsError) Error() string {
	var messages []string
	for _, diagnostic := range diagnostics {
		messages = append(messages, diagnostic.String())
	}
	return strings.Join(messages, "\n")
}

func managedWire(dir string, update bool) error {
	root, err := os.OpenRoot(dir)
	if err != nil {
		return err
	}
	defer root.Close()
	files, ledger, err := wireOwnership(root)
	if err != nil {
		return err
	}
	if !update {
		if diagnostics := backend.VerifyAt(dir, false); len(diagnostics) > 0 {
			return diagnosticsError(diagnostics)
		}
		return nil
	}
	manifest, err := project.Load(dir)
	if err != nil {
		return err
	}
	stage, before, err := stageProject(dir, root, manifest.Config.Directory)
	if err != nil {
		return err
	}
	defer os.RemoveAll(stage)
	if err := preserveStagedLegacyIdentity(stage, manifest); err != nil {
		return err
	}
	next, err := regenerateOwnedWire(context.Background(), root.Name(), stage, files, ledger)
	if err != nil {
		return err
	}
	if err := checkAuthoredModelAt(stage, manifest.Language); err != nil {
		return err
	}
	if err := project.RemoveVerifiedLegacyIdentity(stage, manifest); err != nil {
		return err
	}
	var changes []filetree.Change
	for _, path := range ownedWire {
		changes = append(changes, filetree.Change{Path: filepath.FromSlash(path), Old: files[path], New: next[path]})
	}
	current, err := planning.Inventory(root, manifest.Config.Directory)
	if err != nil {
		return err
	}
	if len(current) != len(before) {
		return errors.New("sources changed while generating Wire")
	}
	for path, image := range before {
		if !image.Equal(current[path]) {
			return fmt.Errorf("%s changed while generating Wire", path)
		}
	}
	changes = append(changes, filetree.Change{Path: wireLedger, Old: ledger, New: wireImage(next)})
	return filetree.Apply(root, changes)
}

func regenerateOwnedWire(ctx context.Context, original, stage string, files map[string]filetree.File, ledger filetree.File) (map[string]filetree.File, error) {
	if diagnostics := backend.VerifyAtContext(ctx, stage, true); len(diagnostics) > 0 {
		return nil, diagnosticsError(diagnostics)
	}
	staged, err := os.OpenRoot(stage)
	if err != nil {
		return nil, err
	}
	defer staged.Close()
	next := map[string]filetree.File{}
	for _, path := range ownedWire {
		local := filepath.FromSlash(path)
		file, err := filetree.Read(staged, local)
		if err != nil {
			return nil, err
		}
		if !file.Exists() {
			return nil, fmt.Errorf("native Wire did not produce %s", path)
		}
		old := files[path]
		if !ledger.Exists() && old.Exists() && !old.Equal(file) && !committedWire(original, local, old) {
			return nil, fmt.Errorf("cannot adopt changed legacy Wire file %s; restore the committed generated file first", path)
		}
		next[path] = file
	}
	return next, nil
}

func committedWire(dir, path string, file filetree.File) bool {
	cmd := exec.Command("git", "show", ":./"+filepath.ToSlash(path))
	cmd.Dir = dir
	data, err := cmd.Output()
	return err == nil && bytes.Equal(data, file.Data)
}

func preserveStagedLegacyIdentity(dir string, manifest project.Manifest) error {
	if !manifest.Legacy || manifest.Language != "go" {
		return nil
	}
	stage, err := os.OpenRoot(dir)
	if err != nil {
		return err
	}
	defer stage.Close()
	return project.PreserveLegacyIdentity(stage, manifest)
}

func stageProject(dir string, root *os.Root, configDirectory string, exclude ...func(string) bool) (string, map[string]filetree.File, error) {
	absolute, err := filepath.Abs(dir)
	if err != nil {
		return "", nil, err
	}
	files, err := planning.Inventory(root, configDirectory, exclude...)
	if err != nil {
		return "", nil, err
	}
	stage, err := os.MkdirTemp(filepath.Dir(absolute), ".groot-stage-")
	if err != nil {
		return "", nil, err
	}
	for path, file := range files {
		target := filepath.Join(stage, path)
		if err = os.MkdirAll(filepath.Dir(target), 0755); err == nil {
			err = os.WriteFile(target, file.Data, file.Mode.Perm())
		}
		if err != nil {
			os.RemoveAll(stage)
			return "", nil, err
		}
	}
	return stage, files, nil
}
