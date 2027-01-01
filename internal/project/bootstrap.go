package project

import (
	"bytes"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/techsavvyash/groot/internal/filetree"
)

// ConfigureScaffold applies a reviewed project document to a fresh, private
// scaffold. A custom configuration path must carry starter defaults with it.
func ConfigureScaffold(dir string, document []byte) (Manifest, error) {
	profile, _, err := ParseDocument(document)
	if err != nil {
		return Manifest{}, err
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		return Manifest{}, err
	}
	defer root.Close()
	original, err := filetree.Read(root, "groot.yaml")
	if err != nil {
		return Manifest{}, err
	}
	starter, _, err := ParseDocument(original.Data)
	if err != nil {
		return Manifest{}, err
	}
	if starter.Name != profile.Name || starter.Language != profile.Language {
		return Manifest{}, errors.New("reviewed profile does not match the generated project")
	}
	changes := []filetree.Change{{Path: "groot.yaml", Old: original, New: filetree.ExistingFile(document, original.Mode)}}
	from, to := filepath.Clean(starter.Config.Directory), filepath.Clean(profile.Config.Directory)
	if from != to {
		// Project creation must not write settings into dependency bundles,
		// version control metadata or the disposable workspace.
		top, _, _ := strings.Cut(filepath.ToSlash(to), "/")
		if strings.EqualFold(top, ".git") || strings.EqualFold(top, ".groot") || top == "node_modules" || top == "dist" {
			return Manifest{}, fmt.Errorf("choose a configuration directory outside %s", top)
		}
		oldPath, newPath := filepath.Join(from, "default.yaml"), filepath.Join(to, "default.yaml")
		defaults, err := filetree.Read(root, oldPath)
		if err != nil {
			return Manifest{}, err
		}
		if !defaults.Exists() {
			return Manifest{}, fmt.Errorf("missing starter defaults in %s", oldPath)
		}
		changes = append(changes, filetree.Change{Path: newPath, New: defaults}, filetree.Change{Path: oldPath, Old: defaults})
		for _, path := range []string{".gitignore", "README.md", "AGENTS.md"} {
			source, err := filetree.Read(root, path)
			if err != nil {
				return Manifest{}, err
			}
			content := source.Data
			for _, filename := range []string{"local.yaml", "default.yaml"} {
				prev, next := filepath.ToSlash(filepath.Join(from, filename)), filepath.ToSlash(filepath.Join(to, filename))
				content = bytes.ReplaceAll(content, []byte(prev), []byte(next))
			}
			changes = append(changes, filetree.Change{Path: path, Old: source, New: filetree.ExistingFile(content, source.Mode)})
		}
	}
	if err := filetree.Apply(root, changes); err != nil {
		return Manifest{}, err
	}
	if from != to && from != "." {
		_ = root.Remove(from) // Only removes an empty former config directory.
	}
	return profile, nil
}
