package cli

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"

	"github.com/techsavvyash/groot/internal/filetree"
	"github.com/techsavvyash/groot/internal/irjson"
	"github.com/techsavvyash/groot/internal/live"
	"github.com/techsavvyash/groot/internal/planning"
	"github.com/techsavvyash/groot/internal/project"
	"golang.org/x/mod/modfile"
)

// Plan every edit before touching the tree. Never adopt the current source
// bytes as the original generator output during a format change.
func projectMigration(root *os.Root, profile filetree.File, manifest project.Manifest, plan []byte) ([]filetree.Change, error) {
	var changes []filetree.Change
	intent, err := filetree.Read(root, "application.yaml")
	if err != nil {
		return nil, err
	}
	if intent.Exists() {
		if plan != nil {
			return nil, errors.New("found both groot.yaml plan and application.yaml. Reconcile the two plans before migrating")
		}
		spec, err := planning.ParseApplication(intent.Data)
		if err != nil {
			return nil, err
		}
		if app := spec.Application; app != nil {
			if app.Name != manifest.Name || app.Language != manifest.Language {
				return nil, errors.New("application.yaml does not target this project")
			}
			if app.Module != "" {
				mod, err := filetree.Read(root, "go.mod")
				if err != nil {
					return nil, err
				}
				if modfile.ModulePath(mod.Data) != app.Module {
					return nil, errors.New("application.yaml module does not match go.mod")
				}
			}
		}
	}
	if manifest.Version != 2 || intent.Exists() {
		data, err := project.WithPlan(profile.Data, intent.Data)
		if err != nil {
			return nil, err
		}
		changes = append(changes, filetree.Change{Path: "groot.yaml", Old: profile, New: filetree.ExistingFile(data, profile.Mode)})
		if intent.Exists() {
			changes = append(changes, filetree.Change{Path: "application.yaml", Old: intent})
		}
	}

	state, err := migrateState(root, manifest.Language)
	if err != nil {
		return nil, err
	}
	changes = append(changes, state...)
	ignore, err := filetree.Read(root, ".gitignore")
	if err != nil {
		return nil, err
	}
	mode := ignore.Mode
	if !ignore.Exists() {
		mode = 0644
	}
	next := filetree.ExistingFile(project.IgnorePatterns(ignore.Data, manifest), mode)
	if !next.Equal(ignore) {
		changes = append(changes, filetree.Change{Path: ".gitignore", Old: ignore, New: next})
	}

	const prior = ".groot/live.json"
	snapshot, err := filetree.Read(root, prior)
	if err != nil {
		return nil, err
	}
	if snapshot.Exists() {
		var observation live.Snapshot
		if irjson.Decode(snapshot.Data, &observation) != nil || observation.Version != 1 || observation.Project != manifest.Name || observation.GeneratedAt.IsZero() || observation.Operations == nil {
			return nil, errors.New("unrecognized .groot/live.json. Move it out of the project before migrating")
		}
		current, err := filetree.Read(root, live.Path)
		if err != nil {
			return nil, err
		}
		if current.Exists() {
			return nil, errors.New("both live snapshots exist. Stop groot dev and run groot clean before migrating")
		}
		changes = append(changes, filetree.Change{Path: live.Path, New: snapshot}, filetree.Change{Path: prior, Old: snapshot})
	}
	return changes, nil
}

func migrateState(root *os.Root, language string) ([]filetree.Change, error) {
	other := project.LegacyGenerated
	if language == "typescript" {
		other = project.LegacyWire
	}
	if _, err := root.Lstat(other); err == nil {
		return nil, fmt.Errorf("unexpected generator metadata for a different language: %s", other)
	} else if !errors.Is(err, os.ErrNotExist) {
		return nil, err
	}
	record, err := readLedger(root, language)
	if err != nil {
		return nil, err
	}
	if !record.Exists() {
		return nil, errors.New("missing generator state. Restore the committed generator files or run groot wire before migrating")
	}
	if language == "go" {
		if _, _, err := wireOwnership(root); err != nil {
			return nil, err
		}
	}
	state := project.State{Version: 1, GeneratedFiles: record.files}
	sections := []struct {
		name, path string
		target     *json.RawMessage
	}{
		{"operations", ".groot.json", &state.Operations},
		{"families", ".groot-families.json", &state.Families},
		{"adapters", ".groot-adapters.json", &state.Adapters},
		{"bindings", ".groot-port-bindings.json", &state.Bindings},
		{"errors", ".groot-errors.json", &state.Errors},
	}
	state.SectionHashes = make(map[string]string)
	var remove []filetree.Change
	for _, section := range sections {
		input, err := filetree.Read(root, section.path)
		if err != nil {
			return nil, err
		}
		hash, owned := record.files[section.path]
		if !input.Exists() && !owned {
			continue
		}
		if record.path != project.LegacyGenerated || !input.Exists() || !owned || hash != wireDigest(input) {
			return nil, fmt.Errorf("missing, untracked or modified generator metadata: %s", section.path)
		}
		var items []any
		if irjson.Decode(input.Data, &items) != nil || items == nil {
			return nil, fmt.Errorf("invalid metadata in %s", section.path)
		}
		*section.target = input.Data
		state.SectionHashes[section.name] = hash
		delete(record.files, section.path)
		remove = append(remove, filetree.Change{Path: section.path, Old: input})
	}
	if record.path == project.StatePath {
		return nil, nil
	}
	next, err := project.StateFile(state)
	if err != nil {
		return nil, err
	}
	if _, err := project.DecodeState(next.Data, language); err != nil {
		return nil, err
	}
	changes := []filetree.Change{{Path: project.StatePath, New: next}, {Path: record.path, Old: record.File}}
	return append(changes, remove...), nil
}
