package starter

import (
	"fmt"
	"os"
	"path/filepath"

	"github.com/techsavvyash/groot/internal/filetree"
)

// Package copies only reviewed template inputs from a source archive into a
// fresh installation stage. The installed toolkit needs no checkout or Git.
func Package(source, target string) error {
	templates, err := List(source)
	if err != nil {
		return err
	}
	src, err := os.OpenRoot(source)
	if err != nil {
		return err
	}
	defer src.Close()
	dest, err := os.OpenRoot(target)
	if err != nil {
		return err
	}
	defer dest.Close()
	if err := dest.Mkdir("examples", 0755); err != nil {
		return err
	}
	copyFile := func(name string) error {
		input, err := filetree.Read(src, name)
		if err != nil {
			return err
		}
		if !input.Exists() {
			return fmt.Errorf("missing starter input %s", name)
		}
		if err := dest.MkdirAll(filepath.Dir(name), 0755); err != nil {
			return err
		}
		return dest.WriteFile(name, input.Data, 0644)
	}
	for _, t := range templates {
		meta, err := readManifest(src, t.Name)
		if err != nil {
			return err
		}
		base := filepath.Join("examples", t.Name)
		for _, path := range []string{"application.yaml", "template.json"} {
			if err := copyFile(filepath.Join(base, path)); err != nil {
				return err
			}
		}
		for _, lang := range t.Languages {
			for _, path := range meta.Files[lang] {
				if err := copyFile(filepath.Join(base, lang, filepath.FromSlash(path))); err != nil {
					return err
				}
			}
		}
	}
	return nil
}
