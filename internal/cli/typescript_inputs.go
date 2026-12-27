package cli

import (
	"crypto/sha256"
	"fmt"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"slices"

	"github.com/techsavvyash/groot/internal/filetree"
)

// Project scripts can run npm pre/post hooks. Keep the bytes reviewed by
// the compiler stable until the script finishes, including additions and
// deletions. A file's timestamp alone cannot detect same-size rewrites.
func typeScriptInputHashes() (map[string][sha256.Size]byte, error) {
	files := map[string][sha256.Size]byte{}
	err := walkBuildInputs(".", ".", func(root *os.Root, path string, _ fs.DirEntry) error {
		file, err := filetree.Read(root, filepath.FromSlash(path))
		if err != nil {
			return err
		}
		if !file.Exists() {
			return fmt.Errorf("%s disappeared while reading build inputs", path)
		}
		files[path] = sha256.Sum256(file.Data)
		return nil
	})
	return files, err
}

type scriptInputChange struct {
	script, path string
}

func (change *scriptInputChange) Error() string {
	return fmt.Sprintf("%s changed a checked input: %s. Run code generation before Groot checks the project", change.script, change.path)
}

func guardTypeScriptScript(script string, run func() error) error {
	before, err := typeScriptInputHashes()
	if err != nil {
		return err
	}
	if err := run(); err != nil {
		return err
	}
	after, err := typeScriptInputHashes()
	if err != nil {
		return err
	}
	for _, path := range slices.Sorted(maps.Keys(before)) {
		if hash, ok := after[path]; !ok || hash != before[path] {
			return &scriptInputChange{script, path}
		}
		delete(after, path)
	}
	if len(after) != 0 {
		return &scriptInputChange{script, slices.Min(slices.Collect(maps.Keys(after)))}
	}
	return nil
}
