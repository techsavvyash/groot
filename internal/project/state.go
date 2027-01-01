package project

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/techsavvyash/groot/internal/filetree"
	"github.com/techsavvyash/groot/internal/irjson"
)

const (
	StatePath       = ".groot/state.json"
	TempPath        = filetree.TempPath
	LegacyWire      = ".groot-wire.json"
	LegacyGenerated = ".groot-generated.json"
)

// State is generated metadata, independent of the manifest and IR versions.
// Preserve the native backend's field order inside each section: ownership
// hashes describe its original JSON representation, including edited files.
type State struct {
	Version        int               `json:"version"`
	Operations     json.RawMessage   `json:"operations,omitempty"`
	Families       json.RawMessage   `json:"families,omitempty"`
	Adapters       json.RawMessage   `json:"adapters,omitempty"`
	Bindings       json.RawMessage   `json:"bindings,omitempty"`
	Errors         json.RawMessage   `json:"errors,omitempty"`
	SectionHashes  map[string]string `json:"sectionHashes,omitempty"`
	GeneratedFiles map[string]string `json:"generatedFiles"`
}

func (s *State) sections() map[string]*json.RawMessage {
	return map[string]*json.RawMessage{"operations": &s.Operations, "families": &s.Families, "adapters": &s.Adapters, "bindings": &s.Bindings, "errors": &s.Errors}
}

func StateFile(state State) (filetree.File, error) {
	var data bytes.Buffer
	encoder := json.NewEncoder(&data)
	encoder.SetIndent("", "  ")
	encoder.SetEscapeHTML(false)
	if err := encoder.Encode(state); err != nil {
		return filetree.File{}, err
	}
	return filetree.ExistingFile(data.Bytes(), 0644), nil
}

// Section digests cover standalone, two-space-indented JSON plus a final
// newline, as written by the TypeScript generator before and after migration.
func sectionDigest(section json.RawMessage) (string, error) {
	var buf bytes.Buffer
	if err := json.Indent(&buf, section, "", "  "); err != nil {
		return "", err
	}
	buf.WriteByte('\n')
	sum := sha256.Sum256(buf.Bytes())
	return hex.EncodeToString(sum[:]), nil
}

func DecodeState(data []byte, language string) (State, error) {
	var s State
	var document map[string]any
	invalid := errors.New("invalid .groot/state.json. Restore the committed generator state")
	if irjson.Decode(data, &document) != nil || json.Unmarshal(data, &s) != nil || s.Version != 1 || s.GeneratedFiles == nil {
		return State{}, invalid
	}
	sections := s.sections()
	for k := range document {
		if k != "version" && k != "generatedFiles" && (language != "typescript" || k != "sectionHashes" && sections[k] == nil) {
			return State{}, invalid
		}
	}
	if language == "typescript" && s.Operations == nil {
		return State{}, invalid
	}
	for name, section := range sections {
		if *section == nil {
			continue
		}
		if (*section)[0] != '[' || s.SectionHashes[name] == "" {
			return State{}, invalid
		}
		if digest, err := sectionDigest(*section); err != nil || digest != s.SectionHashes[name] {
			return State{}, fmt.Errorf("generated file modified: %s (%s)", StatePath, name)
		}
	}
	for name, digest := range s.SectionHashes {
		if sections[name] == nil || *sections[name] == nil || !validDigest(digest) {
			return State{}, invalid
		}
	}
	for name, digest := range s.GeneratedFiles {
		if name == "." || !filepath.IsLocal(name) || strings.Contains(name, "\\") || filepath.ToSlash(filepath.Clean(name)) != name || !validDigest(digest) {
			return State{}, invalid
		}
		if language == "typescript" && !strings.HasPrefix(name, "src/") {
			return State{}, invalid
		}
	}
	return s, nil
}

func validDigest(text string) bool {
	data, err := hex.DecodeString(text)
	return err == nil && len(data) == 32 && text == strings.ToLower(text)
}

// Operations reads both formats without creating or migrating anything.
func Operations(dir string) ([]byte, error) {
	root, err := os.OpenRoot(dir)
	if err != nil {
		return nil, err
	}
	defer root.Close()
	f, err := filetree.Read(root, StatePath)
	if err != nil {
		return nil, err
	}
	if f.Exists() {
		state, err := DecodeState(f.Data, "typescript")
		return state.Operations, err
	}
	old, err := filetree.Read(root, ".groot.json")
	if err != nil {
		return nil, err
	}
	if !old.Exists() {
		return nil, fmt.Errorf("missing %s. Run groot wire or restore the committed file", StatePath)
	}
	return old.Data, nil
}

// Transient reports paths excluded from source inventories and dev reloads.
// The state and pinned runtime are the only persistent Groot-managed inputs.
func Transient(path string) bool {
	// WalkDir may report a pre-existing .GROOT directory on a
	// case-insensitive volume. Never walk our own nested stage.
	if strings.EqualFold(path, TempPath) {
		return true
	}
	return strings.HasPrefix(path, ".groot/") && path != StatePath && path != ".groot/runtime" && !strings.HasPrefix(path, ".groot/runtime/")
}
