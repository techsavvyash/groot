package project

import (
	"bytes"
	"os"
	"path/filepath"

	"github.com/techsavvyash/groot/internal/filetree"
)

type Stage = filetree.Stage

// NewStage is for commands that start with the path of a project.
func NewStage(projectDir, prefix string) (*Stage, error) {
	root, err := os.OpenRoot(projectDir)
	if err != nil {
		return nil, err
	}
	defer root.Close()
	return filetree.NewStage(root, prefix)
}

// StageProject preserves checkout-relative Go replacements and npm file
// dependencies. Only an external relative path needs a sibling checkout.
// Standalone projects can stage everything in their own ignored directory.
func StageProject(root *os.Root, prefix string, source map[string]filetree.File) (*Stage, error) {
	for _, name := range []string{"go.mod", "go.work", "package.json", "tsconfig.json"} {
		data := source[name].Data
		if bytes.Contains(data, []byte("../")) || bytes.Contains(data, []byte(`..\`)) {
			absolute, err := filepath.Abs(root.Name())
			if err != nil {
				return nil, err
			}
			dir, err := os.MkdirTemp(filepath.Dir(absolute), prefix)
			if err != nil {
				return nil, err
			}
			return &Stage{Dir: dir}, nil
		}
	}
	return filetree.NewStage(root, prefix)
}
