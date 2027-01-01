package project

import (
	"bytes"
	"errors"
	"fmt"
	"os"
	"path/filepath"

	"github.com/techsavvyash/groot/internal/filetree"
)

// Stage holds a private working copy or native build output for one command.
// Only remove parent directories we created, and only if still empty.
type Stage struct {
	Dir     string
	parents []string
}

func (s *Stage) Close() {
	if s.Dir != "" {
		_ = os.RemoveAll(s.Dir)
	}
	for i := len(s.parents) - 1; i >= 0; i-- {
		_ = os.Remove(s.parents[i])
	}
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
	return NewStage(root.Name(), prefix)
}

// NewStage does not reuse a path from config or an environment variable.
func NewStage(projectDir, prefix string) (*Stage, error) {
	absolute, err := filepath.Abs(projectDir)
	if err != nil {
		return nil, err
	}
	root, err := os.OpenRoot(absolute)
	if err != nil {
		return nil, err
	}
	defer root.Close()
	const staging = TempPath + "/staging"
	s := &Stage{}
	for _, name := range []string{".groot", TempPath, staging} {
		if err := root.Mkdir(name, 0700); err == nil {
			s.parents = append(s.parents, filepath.Join(absolute, name))
		} else if !errors.Is(err, os.ErrExist) {
			s.Close()
			return nil, err
		} else if err := filetree.CheckDirectory(root, name); err != nil {
			s.Close()
			return nil, fmt.Errorf("unsafe Groot staging path: %w", err)
		}
	}
	s.Dir, err = os.MkdirTemp(filepath.Join(absolute, staging), prefix)
	if err != nil {
		s.Close()
		return nil, err
	}
	return s, nil
}
