// Package delivery publishes native application files and sanitized build metadata.
package delivery

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/techsavvyash/groot/internal/filetree"
	"github.com/techsavvyash/groot/internal/modelquery"
)

const ManifestPath = "dist/groot/manifest.json"

type Metadata struct {
	Version         int               `json:"version"`
	CLI             string            `json:"cliVersion"`
	IR              string            `json:"irVersion"`
	BackendProtocol int               `json:"backendProtocolVersion,omitempty"`
	Runtime         string            `json:"runtimeVersion,omitempty"`
	Language        string            `json:"language"`
	Project         string            `json:"project"`
	Entrypoint      string            `json:"entrypoint"`
	SourceSHA256    string            `json:"sourceSha256"`
	Target          string            `json:"target,omitempty"`
	Providers       map[string]string `json:"providers,omitempty"`
	Files           map[string]string `json:"files"`
}

type Contracts map[string][]byte

func Pretty(value any) ([]byte, error) {
	data, err := json.MarshalIndent(value, "", "  ")
	if err != nil {
		return nil, err
	}
	return append(data, '\n'), nil
}

func digest(data []byte) string {
	hash := sha256.Sum256(data)
	return hex.EncodeToString(hash[:])
}

func managed(path string) bool {
	slash := filepath.ToSlash(path)
	if !filepath.IsLocal(path) || filepath.Clean(path) != path {
		return false
	}
	return strings.HasPrefix(slash, "dist/app/") || strings.HasPrefix(slash, "dist/groot/") || strings.HasPrefix(slash, "dist/contracts/")
}

// Publish replaces only files owned by the current or prior delivery manifest.
func Publish(root *os.Root, meta Metadata, model modelquery.Record, assets map[string]filetree.File, contracts Contracts, compatibility map[string]filetree.File) error {
	for path := range assets {
		if !managed(path) || path == ManifestPath {
			return fmt.Errorf("invalid managed artifact path %s", path)
		}
	}
	for name, data := range contracts {
		if filepath.Base(name) != name || !strings.HasSuffix(name, ".json") || !json.Valid(data) {
			return errors.New("invalid contract artifact")
		}
		assets[filepath.Join("dist", "contracts", name)] = filetree.ExistingFile(data, 0644)
	}
	ir, err := Pretty(model)
	if err != nil {
		return err
	}
	errorCatalog, err := Pretty(modelquery.Rows(model, "errors"))
	if err != nil {
		return err
	}
	assets["dist/groot/ir.json"] = filetree.ExistingFile(ir, 0644)
	assets["dist/groot/errors.json"] = filetree.ExistingFile(errorCatalog, 0644)
	assets["dist/contracts/manifest.json"] = filetree.ExistingFile(contractManifest(contracts), 0644)
	if len(meta.Providers) > 0 {
		data, err := Pretty(meta.Providers)
		if err != nil {
			return err
		}
		assets["dist/groot/providers.json"] = filetree.ExistingFile(data, 0644)
	}
	meta.Files = make(map[string]string, len(assets))
	for path, image := range assets {
		meta.Files[filepath.ToSlash(path)] = digest(image.Data)
	}
	data, err := Pretty(meta)
	if err != nil {
		return err
	}

	previous, manifestFile, err := readMetadata(root)
	if err != nil {
		return err
	}
	var changes []filetree.Change
	for _, path := range slices.Sorted(maps.Keys(assets)) {
		next := assets[path]
		current, err := filetree.Read(root, path)
		if err != nil {
			return err
		}
		checksum, tracked := previous.Files[filepath.ToSlash(path)]
		if current.Exists() && tracked && digest(current.Data) != checksum {
			return fmt.Errorf("build artifact modified: %s", path)
		}
		if current.Exists() && !tracked && !current.Equal(next) {
			return fmt.Errorf("untracked build target: %s", path)
		}
		changes = append(changes, filetree.Change{Path: path, Old: current, New: next})
	}
	for _, slash := range slices.Sorted(maps.Keys(previous.Files)) {
		path := filepath.FromSlash(slash)
		if _, keep := assets[path]; keep {
			continue
		}
		current, err := filetree.Read(root, path)
		if err != nil {
			return err
		}
		if current.Exists() && digest(current.Data) != previous.Files[slash] {
			return fmt.Errorf("build artifact modified: %s", path)
		}
		changes = append(changes, filetree.Change{Path: path, Old: current})
		// Older TypeScript projects also run from dist/index.js. Remove a
		// stale compatibility copy only if it still matches the old build.
		if meta.Language == "typescript" {
			if mirror, ok := TypeScriptMirror(slash); ok {
				if _, replaced := compatibility[mirror]; !replaced {
					old, err := filetree.Read(root, mirror)
					if err != nil {
						return err
					}
					if old.Exists() && digest(old.Data) == previous.Files[slash] {
						changes = append(changes, filetree.Change{Path: mirror, Old: old})
					}
				}
			}
		}
	}
	for _, path := range slices.Sorted(maps.Keys(compatibility)) {
		if !filepath.IsLocal(path) || managed(path) {
			return fmt.Errorf("invalid compatibility artifact path %s", path)
		}
		old, err := filetree.Read(root, path)
		if err != nil {
			return err
		}
		changes = append(changes, filetree.Change{Path: path, Old: old, New: compatibility[path]})
	}
	changes = append(changes, filetree.Change{Path: ManifestPath, Old: manifestFile, New: filetree.ExistingFile(data, 0644)})
	return filetree.Apply(root, changes)
}

func contractManifest(contracts Contracts) []byte {
	type artifact struct {
		Filename string `json:"filename"`
		SHA256   string `json:"sha256"`
	}
	list := []artifact{}
	for _, name := range slices.Sorted(maps.Keys(contracts)) {
		list = append(list, artifact{name, digest(contracts[name])})
	}
	data, _ := Pretty(struct {
		Version   int        `json:"version"`
		Contracts []artifact `json:"contracts"`
	}{1, list})
	return data
}

func readMetadata(root *os.Root) (Metadata, filetree.File, error) {
	var meta Metadata
	file, err := filetree.Read(root, ManifestPath)
	if err != nil || !file.Exists() {
		return meta, file, err
	}
	if err := json.Unmarshal(file.Data, &meta); err != nil || meta.Version != 1 || meta.Files == nil {
		return meta, file, errors.New("invalid build artifact manifest")
	}
	for path, hash := range meta.Files {
		if !managed(filepath.FromSlash(path)) || path == ManifestPath || len(hash) != 64 {
			return meta, file, errors.New("invalid build artifact manifest entry")
		}
		if _, err := hex.DecodeString(hash); err != nil {
			return meta, file, errors.New("invalid build artifact manifest checksum")
		}
	}
	return meta, file, nil
}

func Verify(root *os.Root, language, project, cli, runtime string, expectedModel ...modelquery.Record) error {
	meta, file, err := readMetadata(root)
	if err != nil || !file.Exists() {
		return err
	}
	if meta.Language != language || meta.Project != project || meta.CLI != cli || meta.Runtime != runtime || meta.IR != "2.0" {
		return errors.New("built artifacts use incompatible Groot versions or project settings")
	}
	currentSource, err := SourceDigest(root, language)
	if err != nil {
		return err
	}
	if currentSource != meta.SourceSHA256 {
		return errors.New("built source fingerprint is stale; run groot build")
	}
	if len(meta.Providers) > 0 || meta.Files["dist/groot/providers.json"] != "" {
		data, err := Pretty(meta.Providers)
		if err != nil || len(meta.Providers) == 0 || meta.Files["dist/groot/providers.json"] != digest(data) {
			return errors.New("built provider choices are stale; run groot build")
		}
	}
	if len(expectedModel) > 0 {
		pins, err := modelquery.ProviderChoices(expectedModel[0], meta.Providers)
		if err != nil || !maps.Equal(pins, meta.Providers) {
			return errors.New("built provider choices do not match the application")
		}

		data, err := Pretty(expectedModel[0])
		if err != nil {
			return err
		}
		if meta.Files["dist/groot/ir.json"] != digest(data) {
			return errors.New("built IR is stale; run groot build")
		}
	}
	for _, path := range slices.Sorted(maps.Keys(meta.Files)) {
		file, err := filetree.Read(root, filepath.FromSlash(path))
		if err != nil {
			return err
		}
		if !file.Exists() || meta.Files[path] != digest(file.Data) {
			return fmt.Errorf("built artifact missing or stale: %s", path)
		}
	}
	return nil
}
