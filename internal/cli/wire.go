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
	"github.com/techsavvyash/groot/internal/irjson"
	"github.com/techsavvyash/groot/internal/planning"
	"github.com/techsavvyash/groot/internal/project"
)

const wireLedger = project.StatePath

var ownedWire = []string{"cmd/service/wire.go", "cmd/service/wire_gen.go"}

func wireDigest(file filetree.File) string {
	hash := sha256.Sum256(file.Data)
	return hex.EncodeToString(hash[:])
}

type legacyWireState struct {
	Version int               `json:"version"`
	Files   map[string]string `json:"files"`
}

type wireRecord struct {
	filetree.File
	path  string
	files map[string]string
}

func readLedger(root *os.Root, language string) (wireRecord, error) {
	var record wireRecord
	legacy := project.LegacyWire
	if language == "typescript" {
		legacy = project.LegacyGenerated
	}
	f, err := filetree.Read(root, wireLedger)
	if err != nil {
		return record, err
	}
	prior, err := filetree.Read(root, legacy)
	if err != nil {
		return record, err
	}
	if f.Exists() && prior.Exists() {
		return record, errors.New("mixed generator state: remove the obsolete root ledger after verifying .groot/state.json")
	}
	record.path, record.File = wireLedger, f
	if f.Exists() {
		state, err := project.DecodeState(f.Data, language)
		if err != nil {
			return record, err
		}
		record.files = state.GeneratedFiles
	} else if prior.Exists() {
		record.path, record.File = legacy, prior
		if language == "go" {
			var data legacyWireState
			if irjson.Decode(prior.Data, &data) != nil || data.Version != 1 {
				return record, errors.New("invalid Wire ownership ledger")
			}
			record.files = data.Files
		} else if irjson.Decode(prior.Data, &record.files) != nil || record.files == nil {
			return record, errors.New("invalid TypeScript generated-file ledger")
		}
	}
	return record, nil
}

// Report missing owned outputs before model extraction. With no composition
// the model would otherwise blame the user's workflow or Go dependencies.
func checkWiringPresence(language string, asJSON bool) error {
	root, err := os.OpenRoot(".")
	if err != nil {
		return err
	}
	defer root.Close()
	record, err := readLedger(root, language)
	if err != nil {
		return err
	}
	outputs := record.files
	for _, path := range slices.Sorted(maps.Keys(outputs)) {
		if language == "go" {
			if !slices.Contains(ownedWire, path) {
				continue
			}
		} else if path != ".groot.json" && !slices.Contains(typeScriptWireArtifacts, path) && !generatedControllerPath.MatchString(path) {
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

func wireOwnership(root *os.Root) (map[string]filetree.File, wireRecord, error) {
	files := map[string]filetree.File{}
	ledger, err := readLedger(root, "go")
	if err != nil {
		return nil, ledger, err
	}
	if ledger.Exists() && len(ledger.files) != len(ownedWire) {
		return nil, ledger, errors.New("invalid Wire ownership ledger")
	}
	for _, path := range ownedWire {
		file, err := filetree.Read(root, filepath.FromSlash(path))
		if err != nil {
			return nil, ledger, err
		}
		if ledger.Exists() {
			// An absent output can be recreated in a private stage. Never
			// accept a malformed ledger or replace an edited output.
			digest, err := hex.DecodeString(ledger.files[path])
			if err != nil || len(digest) != sha256.Size {
				return nil, ledger, errors.New("invalid Wire ownership ledger")
			}
			if file.Exists() && ledger.files[path] != wireDigest(file) {
				return nil, ledger, fmt.Errorf("generated Wire file modified: %s", path)
			}
		}
		files[path] = file
	}
	return files, ledger, nil
}

func (record wireRecord) apply(root *os.Root, files map[string]filetree.File, changes []filetree.Change) error {
	hashes := map[string]string{}
	for path, file := range files {
		hashes[path] = wireDigest(file)
	}
	var next filetree.File
	if record.path == project.LegacyWire {
		data, err := json.MarshalIndent(legacyWireState{Version: 1, Files: hashes}, "", "  ")
		if err != nil {
			return err
		}
		next = filetree.ExistingFile(append(data, '\n'), 0644)
	} else {
		var err error
		next, err = project.StateFile(project.State{Version: 1, GeneratedFiles: hashes})
		if err != nil {
			return err
		}
	}
	return filetree.Apply(root, append(changes, filetree.Change{Path: record.path, Old: record.File, New: next}))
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
	return ledger.apply(root, files, nil)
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
	workspace, before, err := stageProject(root, manifest.Config.Directory)
	if err != nil {
		return err
	}
	defer workspace.Close()
	stage := workspace.Dir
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
	return ledger.apply(root, next, changes)
}

func regenerateOwnedWire(ctx context.Context, original, stage string, files map[string]filetree.File, ledger wireRecord) (map[string]filetree.File, error) {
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

func stageProject(root *os.Root, configDirectory string, exclude ...func(string) bool) (*project.Stage, map[string]filetree.File, error) {
	files, err := planning.Inventory(root, configDirectory, exclude...)
	if err != nil {
		return nil, nil, err
	}
	stage, err := project.StageProject(root, ".groot-stage-", files)
	if err != nil {
		return nil, nil, err
	}
	for path, file := range files {
		target := filepath.Join(stage.Dir, path)
		if err = os.MkdirAll(filepath.Dir(target), 0755); err == nil {
			err = os.WriteFile(target, file.Data, file.Mode.Perm())
		}
		if err != nil {
			stage.Close()
			return nil, nil, err
		}
	}
	return stage, files, nil
}
