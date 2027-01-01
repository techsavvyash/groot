package delivery

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"

	"github.com/techsavvyash/groot/internal/filetree"
	"github.com/techsavvyash/groot/internal/project"
	"github.com/techsavvyash/groot/internal/toolkit"
)

// SourceDigest fingerprints build inputs without including deployment values.
func SourceDigest(root *os.Root, language string) (string, error) {
	sources := map[string]string{}
	for _, name := range []string{project.StatePath, "groot.yaml", "go.mod", "go.sum", "package.json", "package-lock.json", "tsconfig.json", ".groot.json", ".groot-generated.json"} {
		file, err := filetree.Read(root, name)
		if err != nil {
			return "", err
		}
		if file.Exists() {
			sources[name] = digest(file.Data)
		}
	}
	bases := []string{"src", "migrations"}
	if language == "go" {
		bases = []string{"cmd", "internal", "pkg", "migrations"}
	}
	for _, base := range bases {
		err := fs.WalkDir(root.FS(), base, func(path string, entry fs.DirEntry, err error) error {
			if err != nil {
				return err
			}
			if entry.IsDir() {
				return nil
			}
			name := entry.Name()
			extension := filepath.Ext(name)
			if name != "groot.model.yaml" && name != "heimdall.permissions.json" && extension != ".sql" && extension != ".go" && extension != ".ts" && extension != ".mts" &&
				extension != ".cts" && extension != ".tsx" && extension != ".js" && extension != ".mjs" && extension != ".cjs" {
				return nil
			}
			if strings.HasSuffix(name, "_test.go") {
				return nil
			}
			file, err := filetree.Read(root, filepath.FromSlash(path))
			if err != nil {
				return err
			}
			sources[path] = digest(file.Data)
			return nil
		})
		if err != nil && !os.IsNotExist(err) {
			return "", err
		}
	}
	identity, err := runtimeSourceDigest(root, language)
	if err != nil {
		return "", err
	}
	sources["runtime"] = identity
	hash := sha256.New()
	for _, name := range slices.Sorted(maps.Keys(sources)) {
		fmt.Fprintf(hash, "%s\x00%s\n", name, sources[name])
	}
	return hex.EncodeToString(hash.Sum(nil)), nil
}

func runtimeSourceDigest(root *os.Root, language string) (string, error) {
	var base string
	if language == "typescript" {
		installed, err := toolkit.InstalledTypeScriptRuntime(root)
		if err != nil {
			return "", err
		}
		base = filepath.Join(root.Name(), installed, "dist")
		manifest, err := filetree.Read(root, "package.json")
		if err != nil {
			return "", err
		}
		var pkg struct{ Dependencies map[string]string }
		if manifest.Exists() {
			if err := json.Unmarshal(manifest.Data, &pkg); err != nil {
				return "", errors.New("invalid TypeScript application package")
			}
		}
		if pkg.Dependencies["@groot/typescript-storage"] != "" {
			storage, err := toolkit.InstalledTypeScriptStorage(root)
			if err != nil {
				return "", err
			}
			coreHash, err := RuntimeFilesDigest(base, language)
			if err != nil {
				return "", err
			}
			storageHash, err := RuntimeFilesDigest(filepath.Join(root.Name(), storage, "dist"), language)
			if err != nil {
				return "", err
			}
			return digest([]byte(coreHash + "\n" + storageHash)), nil
		}
	} else {
		command := exec.Command("go", "list", "-m", "-json", "github.com/techsavvyash/groot/runtimes/go")
		command.Dir = root.Name()
		data, err := command.Output()
		if err != nil {
			return "", errors.New("could not identify the Go runtime build inputs")
		}
		var module struct {
			Dir, Version string
			Replace      *struct{ Dir, Version string }
		}
		if err := json.Unmarshal(data, &module); err != nil {
			return "", errors.New("invalid Go runtime module metadata")
		}
		base = module.Dir
		if module.Replace != nil && module.Replace.Dir != "" {
			base = module.Replace.Dir
		}
		if base == "" {
			return module.Version, nil
		}
	}
	return RuntimeFilesDigest(base, language)
}

// RuntimeFilesDigest hashes native runtime source or installed Node runtime JS.
func RuntimeFilesDigest(dir, language string) (string, error) {
	root, err := os.OpenRoot(dir)
	if err != nil {
		return "", err
	}
	defer root.Close()
	hash := sha256.New()
	err = fs.WalkDir(root.FS(), ".", func(path string, entry fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if entry.IsDir() {
			return nil
		}
		name := entry.Name()
		if language == "go" {
			if !strings.HasSuffix(name, ".go") && name != "go.mod" && name != "go.sum" && path != "storage/postgres.sql" || strings.HasSuffix(name, "_test.go") {
				return nil
			}
		} else if !strings.HasSuffix(name, ".js") && !strings.HasSuffix(name, ".mjs") && !strings.HasSuffix(name, ".cjs") {
			return nil
		}
		file, err := filetree.Read(root, filepath.FromSlash(path))
		if err != nil {
			return err
		}
		fmt.Fprintf(hash, "%s\x00%s\n", path, digest(file.Data))
		return nil
	})
	if err != nil {
		return "", err
	}
	return hex.EncodeToString(hash.Sum(nil)), nil
}
