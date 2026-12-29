package delivery

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"

	"github.com/techsavvyash/groot/internal/filetree"
	"github.com/techsavvyash/groot/internal/toolkit"
)

type dependency struct {
	Resolved  string `json:"resolved,omitempty"`
	Version   string `json:"version"`
	Integrity string `json:"integrity,omitempty"`
	Dev       bool   `json:"dev,omitempty"`
	Optional  bool   `json:"optional,omitempty"`
	Link      bool   `json:"link,omitempty"`
}

func TypeScriptAssets(project *os.Root, compiled string, name string) (map[string]filetree.File, error) {
	files := map[string]filetree.File{}
	output, err := os.OpenRoot(compiled)
	if err != nil {
		return nil, err
	}
	defer output.Close()
	if err := collect(output, ".", "dist/app", files, func(path string, entry fs.DirEntry) bool {
		return !entry.IsDir() && !strings.HasSuffix(path, ".js") && !strings.HasSuffix(path, ".mjs") &&
			!strings.HasSuffix(path, ".cjs") && !strings.HasSuffix(path, ".json")
	}); err != nil {
		return nil, err
	}
	if !files["dist/app/index.js"].Exists() {
		return nil, errors.New("TypeScript build did not emit index.js")
	}
	packageJSON, err := Pretty(map[string]any{"name": name, "type": "module", "private": true})
	if err != nil {
		return nil, err
	}
	files["dist/app/package.json"] = filetree.ExistingFile(packageJSON, 0644)
	lock, err := filetree.Read(project, "package-lock.json")
	if err != nil {
		return nil, err
	}
	if !lock.Exists() {
		return nil, errors.New("package-lock.json is required to build a portable TypeScript application")
	}
	var manifest struct {
		LockfileVersion int
		Packages        map[string]dependency
	}
	if err := json.Unmarshal(lock.Data, &manifest); err != nil || manifest.LockfileVersion < 2 || manifest.Packages == nil {
		return nil, errors.New("invalid TypeScript dependency lock")
	}
	production := map[string]dependency{}
	for path, pkg := range manifest.Packages {
		if path == "" || pkg.Dev {
			continue
		}
		if path == toolkit.BundleDir+"/typescript" || path == toolkit.BundleDir+"/typescript/storage" {
			continue
		}
		local := filepath.FromSlash(path)
		source := local
		if !strings.HasPrefix(path, "node_modules/") || !filepath.IsLocal(local) || filepath.Clean(local) != local {
			return nil, errors.New("TypeScript delivery requires pinned, installed production packages")
		}
		if pkg.Link {
			link := toolkit.BundleDir + "/typescript"
			resolve := toolkit.InstalledTypeScriptRuntime
			switch path {
			case "node_modules/@groot/typescript-storage":
				link += "/storage"
				resolve = toolkit.InstalledTypeScriptStorage
			case "node_modules/@groot/typescript-runtime":
			default:
				return nil, errors.New("unexpected linked production dependency")
			}
			if filepath.ToSlash(filepath.Clean(filepath.FromSlash(pkg.Resolved))) != link {
				return nil, errors.New("unexpected pinned dependency target")
			}
			source, err = resolve(project)
			if err != nil {
				return nil, err
			}
			if source != filepath.FromSlash(link) {
				return nil, errors.New("TypeScript runtime lock and installed package differ")
			}
			pkg = manifest.Packages[link]
		}
		pkg.Resolved = ""
		file, err := filetree.Read(project, filepath.Join(source, "package.json"))
		if err != nil {
			return nil, err
		}
		if !file.Exists() && pkg.Optional {
			continue
		}
		var version struct{ Version string }
		if !file.Exists() || json.Unmarshal(file.Data, &version) != nil || pkg.Version == "" || version.Version != pkg.Version {
			return nil, fmt.Errorf("installed dependency differs from the lock: %s", path)
		}
		production[path] = pkg
		if err := collect(project, source, filepath.Join("dist", "app", local), files, func(path string, entry fs.DirEntry) bool {
			// Each nested dependency is processed from its own lock entry.
			if entry.Name() == "node_modules" || entry.Name() == ".bin" || entry.Name() == ".git" {
				return true
			}
			if strings.HasPrefix(entry.Name(), ".env") || entry.Name() == ".npmrc" || strings.HasSuffix(entry.Name(), ".map") {
				return true
			}
			if local == filepath.Join("node_modules", "@groot", "typescript-runtime") {
				return path == "src" || path == "storage"
			}
			return (path == "src" || path == ".gitignore" || path == "test") &&
				local == filepath.Join("node_modules", "@groot", "typescript-storage")
		}); err != nil {
			return nil, err
		}
	}
	if !files["dist/app/node_modules/@groot/typescript-runtime/package.json"].Exists() {
		return nil, errors.New("TypeScript runtime dependency is not installed")
	}
	locked, err := Pretty(production)
	if err != nil {
		return nil, err
	}
	files["dist/groot/production-lock.json"] = filetree.ExistingFile(locked, 0644)
	return files, nil
}

func collect(root *os.Root, source, target string, files map[string]filetree.File, skip func(string, fs.DirEntry) bool) error {
	return fs.WalkDir(root.FS(), filepath.ToSlash(source), func(path string, entry fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		relative, err := filepath.Rel(source, filepath.FromSlash(path))
		if err != nil {
			return err
		}
		if relative == "." {
			return nil
		}
		if skip(relative, entry) {
			if entry.IsDir() {
				return fs.SkipDir
			}
			return nil
		}
		if entry.IsDir() {
			return nil
		}
		file, err := filetree.Read(root, filepath.FromSlash(path))
		if err != nil {
			return err
		}
		files[filepath.Join(target, relative)] = file
		return nil
	})
}

// TypeScriptMirror maps deployable application code to its legacy dist/ path.
func TypeScriptMirror(path string) (string, bool) {
	rel, ok := strings.CutPrefix(filepath.ToSlash(path), "dist/app/")
	if !ok || !filepath.IsLocal(rel) || strings.HasPrefix(rel, "node_modules/") || rel == "package.json" || rel == "groot.yaml" {
		return "", false
	}
	mirror := filepath.Join("dist", filepath.FromSlash(rel))
	return mirror, !managed(mirror)
}
