package toolkit

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/techsavvyash/groot/internal/filetree"
	"golang.org/x/mod/modfile"
)

const BundleDir = ".groot/runtime"
const RuntimeABI = 1
const bundleManifest = BundleDir + "/manifest.json"
const goRuntimeModule = "github.com/techsavvyash/groot/runtimes/go"

type bundle struct {
	Version  int               `json:"version"`
	Toolkit  string            `json:"toolkitRevision,omitempty"`
	Language string            `json:"language"`
	ABI      int               `json:"runtimeABI,omitempty"`
	Files    map[string]string `json:"files"`
}

func Vendor(project, framework, language string) error {
	root, err := os.OpenRoot(project)
	if err != nil {
		return err
	}
	defer root.Close()
	content := map[string]filetree.File{}
	base := filepath.Join(BundleDir, language)
	if err := collectRuntimeAssets(content, filepath.Join(framework, "runtimes", language), base, language); err != nil {
		return err
	}
	// Keep the optional PostgreSQL adapter next to the pinned runtime. No
	// database dependencies are installed until a service opts into the driver.
	if language == "typescript" {
		storage := filepath.Join(framework, "runtimes", "typescript-storage")
		if info, err := os.Stat(storage); err == nil && info.IsDir() {
			if err := collectRuntimeAssets(content, storage, filepath.Join(base, "storage"), language); err != nil {
				return err
			}
			for _, path := range []string{"package.json", "dist/index.js", "dist/index.d.ts"} {
				if !content[filepath.Join(base, "storage", path)].Exists() {
					return errors.New("TypeScript storage runtime is incomplete. Build the toolkit before pinning it")
				}
			}
			// Applications created by older toolkits ignore every dist directory.
			// Keep this exception inside the pinned package, including on upgrade.
			content[filepath.Join(base, "storage", ".gitignore")] = filetree.ExistingFile([]byte("!/dist/\n!/dist/**\n"), 0644)
		} else if !os.IsNotExist(err) {
			return errors.New("invalid TypeScript storage runtime directory")
		}
	}
	meta := bundle{Version: 1, Toolkit: CurrentRevision(), Language: language, ABI: RuntimeABI, Files: map[string]string{}}
	var changes []filetree.Change
	for _, path := range slices.Sorted(maps.Keys(content)) {
		file, err := filetree.Read(root, path)
		if err != nil {
			return err
		}
		if file.Exists() {
			return fmt.Errorf("bundled runtime target already exists: %s", path)
		}
		meta.Files[filepath.ToSlash(path)] = digest(content[path].Data)
		changes = append(changes, filetree.Change{Path: path, Old: file, New: content[path]})
	}
	if len(changes) == 0 {
		return errors.New("toolkit runtime has no distributable files")
	}
	oldManifest, err := filetree.Read(root, filepath.FromSlash(bundleManifest))
	if err != nil {
		return err
	}
	if oldManifest.Exists() {
		return errors.New("project already contains a pinned runtime")
	}
	metadata, err := json.MarshalIndent(meta, "", "  ")
	if err != nil {
		return err
	}
	changes = append(changes, filetree.Change{Path: filepath.FromSlash(bundleManifest), Old: oldManifest, New: filetree.ExistingFile(append(metadata, '\n'), 0644)})
	dependency, err := pinDependency(root, language)
	if err != nil {
		return err
	}
	changes = append(changes, dependency)
	return filetree.Apply(root, changes)
}

func collectRuntimeAssets(content map[string]filetree.File, src, destination, language string) error {
	native, err := os.OpenRoot(src)
	if err != nil {
		return err
	}
	defer native.Close()
	return fs.WalkDir(native.FS(), ".", func(path string, entry fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if path == "." {
			return nil
		}
		if entry.IsDir() {
			if strings.HasPrefix(entry.Name(), ".") || entry.Name() == "node_modules" || entry.Name() == "test" || entry.Name() == "tests" ||
				language == "typescript" && path != "dist" && !strings.HasPrefix(path, "dist/") {
				return fs.SkipDir
			}
			return nil
		}
		if !runtimeAsset(path, language) {
			return nil
		}
		file, err := filetree.Read(native, filepath.FromSlash(path))
		if err != nil {
			return err
		}
		data := file.Data
		if language == "typescript" && path == "package.json" {
			var pkg map[string]any
			if err := json.Unmarshal(data, &pkg); err != nil {
				return err
			}
			delete(pkg, "devDependencies")
			delete(pkg, "scripts")
			pkg["grootRuntimeABI"] = RuntimeABI
			data, err = json.MarshalIndent(pkg, "", "  ")
			if err != nil {
				return err
			}
			data = append(data, '\n')
		}
		content[filepath.Join(destination, filepath.FromSlash(path))] = filetree.ExistingFile(data, 0644)
		return nil
	})
}

func runtimeAsset(path, language string) bool {
	name := filepath.Base(path)
	if name == "LICENSE" || name == "LICENSE.md" || name == "NOTICE" {
		return true
	}
	if language == "go" {
		return name == "go.mod" || name == "go.sum" || path == "storage/postgres.sql" ||
			strings.HasSuffix(name, ".go") && !strings.HasSuffix(name, "_test.go")
	}
	path = strings.TrimPrefix(path, "storage/")
	if path == "package.json" {
		return true
	}
	return strings.HasPrefix(path, "dist/") && (strings.HasSuffix(path, ".js") || strings.HasSuffix(path, ".d.ts") || strings.HasSuffix(path, ".json"))
}

func pinDependency(root *os.Root, language string) (filetree.Change, error) {
	path := "go.mod"
	if language == "typescript" {
		path = "package.json"
	}
	file, err := filetree.Read(root, path)
	if err != nil {
		return filetree.Change{}, err
	}
	if !file.Exists() {
		return filetree.Change{}, fmt.Errorf("missing %s", path)
	}
	var data []byte
	if language == "go" {
		mod, err := modfile.Parse(path, file.Data, nil)
		if err != nil {
			return filetree.Change{}, err
		}
		if err := mod.AddReplace(goRuntimeModule, "", "./"+BundleDir+"/go", ""); err != nil {
			return filetree.Change{}, err
		}
		data, err = mod.Format()
		if err != nil {
			return filetree.Change{}, err
		}
	} else {
		var pkg map[string]any
		if err := json.Unmarshal(file.Data, &pkg); err != nil {
			return filetree.Change{}, err
		}
		dependencies, ok := pkg["dependencies"].(map[string]any)
		if !ok {
			return filetree.Change{}, errors.New("TypeScript project is missing dependencies")
		}
		dependencies["@groot/typescript-runtime"] = "file:./" + BundleDir + "/typescript"
		if _, usesStorage := dependencies["@groot/typescript-storage"]; usesStorage {
			dependencies["@groot/typescript-storage"] = "file:./" + BundleDir + "/typescript/storage"
		}
		data, err = json.MarshalIndent(pkg, "", "  ")
		if err != nil {
			return filetree.Change{}, err
		}
		data = append(data, '\n')
	}
	return filetree.Change{Path: path, Old: file, New: filetree.ExistingFile(data, file.Mode.Perm())}, nil
}

func VerifyBundle(root *os.Root, language string) error {
	file, err := filetree.Read(root, filepath.FromSlash(bundleManifest))
	if err != nil {
		return err
	}
	pinned, err := referencesBundle(root, language)
	if err != nil {
		return err
	}
	_, dirErr := root.Lstat(filepath.FromSlash(BundleDir))
	if dirErr != nil && !os.IsNotExist(dirErr) {
		return dirErr
	}
	if !file.Exists() {
		if pinned || dirErr == nil {
			return errors.New("pinned Groot runtime manifest is missing")
		}
		return nil
	}
	if !pinned {
		return errors.New("project dependency does not point to its pinned Groot runtime")
	}
	var meta bundle
	if json.Unmarshal(file.Data, &meta) != nil || meta.Version != 1 || meta.Language != language || len(meta.Files) == 0 {
		return errors.New("invalid pinned Groot runtime manifest")
	}
	if meta.Toolkit != "" {
		if _, err := hex.DecodeString(meta.Toolkit); err != nil || (len(meta.Toolkit) != 40 && len(meta.Toolkit) != 64) {
			return errors.New("invalid pinned Groot toolkit revision")
		}
	}
	if meta.ABI != 0 && meta.ABI != RuntimeABI {
		return fmt.Errorf("unsupported pinned Groot runtime ABI %d (supported ABI %d)", meta.ABI, RuntimeABI)
	}
	required := []string{"go.mod"}
	if language == "typescript" {
		required = []string{"package.json", "dist/index.js", "dist/index.d.ts"}
		if _, available := meta.Files[BundleDir+"/typescript/storage/package.json"]; available {
			required = append(required, "storage/dist/index.js", "storage/dist/index.d.ts")
		}
	}
	for _, path := range required {
		if meta.Files[BundleDir+"/"+language+"/"+path] == "" {
			return errors.New("pinned Groot runtime manifest omits required package files")
		}
	}
	for _, path := range slices.Sorted(maps.Keys(meta.Files)) {
		local := filepath.FromSlash(path)
		if !strings.HasPrefix(path, BundleDir+"/"+language+"/") || !filepath.IsLocal(local) || filepath.Clean(local) != local {
			return errors.New("unsafe pinned Groot runtime path")
		}
		image, err := filetree.Read(root, local)
		if err != nil {
			return err
		}
		if !image.Exists() || digest(image.Data) != meta.Files[path] {
			return fmt.Errorf("pinned Groot runtime file is missing or changed: %s", path)
		}
	}
	base := BundleDir + "/" + language
	if err := fs.WalkDir(root.FS(), base, func(path string, entry fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if entry.IsDir() {
			return nil
		}
		if runtimeAsset(strings.TrimPrefix(path, base+"/"), language) {
			if _, ok := meta.Files[path]; !ok {
				return fmt.Errorf("unexpected pinned Groot runtime file: %s", path)
			}
		}
		return nil
	}); err != nil {
		return err
	}
	return nil
}

func digest(data []byte) string {
	hash := sha256.Sum256(data)
	return hex.EncodeToString(hash[:])
}

// InstalledTypeScriptRuntime accepts an ordinary installed package or the one
// project-local link created by npm for a checked-in Groot runtime bundle.
func InstalledTypeScriptRuntime(root *os.Root) (string, error) {
	return installedTypeScriptPackage(root, "typescript-runtime", BundleDir+"/typescript")
}

// InstalledTypeScriptStorage verifies the optional adapter's own link. Never
// accept the core runtime link in its place, even at the same package version.
func InstalledTypeScriptStorage(root *os.Root) (string, error) {
	return installedTypeScriptPackage(root, "typescript-storage", BundleDir+"/typescript/storage")
}

func installedTypeScriptPackage(root *os.Root, name, bundled string) (string, error) {
	path := filepath.Join("node_modules", "@groot", name)
	info, err := root.Lstat(path)
	if err != nil {
		return "", err
	}
	if info.IsDir() {
		return path, nil
	}
	if info.Mode()&os.ModeSymlink == 0 {
		return "", errors.New("installed TypeScript runtime is not a directory")
	}
	link, err := root.Readlink(path)
	if err != nil {
		return "", err
	}
	bundle := filepath.FromSlash(bundled)
	if filepath.IsAbs(link) || filepath.Clean(filepath.Join(filepath.Dir(path), link)) != bundle {
		return "", errors.New("installed TypeScript runtime link does not point to the pinned project bundle")
	}
	if err := VerifyBundle(root, "typescript"); err != nil {
		return "", err
	}
	return bundle, nil
}

func referencesBundle(root *os.Root, language string) (bool, error) {
	if language == "go" {
		file, err := filetree.Read(root, "go.mod")
		if err != nil || !file.Exists() {
			return false, err
		}
		mod, err := modfile.Parse("go.mod", file.Data, nil)
		if err != nil {
			return false, err
		}
		matches := 0
		for _, replacement := range mod.Replace {
			if replacement.Old.Path == goRuntimeModule && filepath.Clean(replacement.New.Path) == filepath.FromSlash(BundleDir+"/go") {
				if replacement.Old.Version != "" || replacement.New.Version != "" {
					return false, errors.New("invalid pinned Go runtime replacement")
				}
				matches++
			}
		}
		if matches > 0 {
			for _, replacement := range mod.Replace {
				if replacement.Old.Path == goRuntimeModule && filepath.Clean(replacement.New.Path) != filepath.FromSlash(BundleDir+"/go") {
					return false, errors.New("Go runtime replacement bypasses the pinned bundle")
				}
			}
		}
		return matches == 1, nil
	}
	file, err := filetree.Read(root, "package.json")
	if err != nil || !file.Exists() {
		return false, err
	}
	var pkg struct{ Dependencies map[string]string }
	if err := json.Unmarshal(file.Data, &pkg); err != nil {
		return false, errors.New("invalid TypeScript package manifest")
	}
	dependency := pkg.Dependencies["@groot/typescript-runtime"]
	pinned := strings.HasPrefix(dependency, "file:") && filepath.Clean(strings.TrimPrefix(dependency, "file:")) == filepath.FromSlash(BundleDir+"/typescript")
	if !pinned {
		return false, nil
	}
	lock, err := filetree.Read(root, "package-lock.json")
	if err != nil {
		return false, err
	}
	var pkgLock struct {
		Packages map[string]struct {
			Resolved     string
			Link         bool
			Dependencies map[string]string
		}
	}
	if !lock.Exists() || json.Unmarshal(lock.Data, &pkgLock) != nil {
		return false, errors.New("pinned TypeScript runtime requires package-lock.json")
	}
	locked := pkgLock.Packages["node_modules/@groot/typescript-runtime"]
	if !locked.Link || filepath.Clean(locked.Resolved) != filepath.FromSlash(BundleDir+"/typescript") || pkgLock.Packages[""].Dependencies["@groot/typescript-runtime"] != dependency {
		return false, errors.New("package-lock.json does not point to the pinned TypeScript runtime")
	}
	const storage = "@groot/typescript-storage"
	if api, present := pkg.Dependencies[storage]; present {
		expected := filepath.FromSlash(BundleDir + "/typescript/storage")
		entry := pkgLock.Packages["node_modules/"+storage]
		if !strings.HasPrefix(api, "file:") || filepath.Clean(strings.TrimPrefix(api, "file:")) != expected ||
			!entry.Link || filepath.Clean(entry.Resolved) != expected || pkgLock.Packages[""].Dependencies[storage] != api {
			return false, errors.New("the TypeScript storage dependency must point to the pinned storage package")
		}
		if _, err := root.Stat(filepath.Join(expected, "package.json")); err != nil {
			return false, errors.New("missing pinned TypeScript storage package")
		}
	}
	return true, nil
}

// ReplaceInStage removes only the verified runtime owned by the stage, then pins
// a fresh copy from the requested compatible framework. The live project is untouched.
func ReplaceInStage(project, framework, language string) error {
	root, err := os.OpenRoot(project)
	if err != nil {
		return err
	}
	defer root.Close()
	if err := VerifyBundle(root, language); err != nil {
		return err
	}
	ledger, err := filetree.Read(root, bundleManifest)
	if err != nil {
		return err
	}
	if !ledger.Exists() {
		return errors.New("runtime update requires a pinned Groot runtime")
	}
	var old bundle
	if err := json.Unmarshal(ledger.Data, &old); err != nil {
		return err
	}
	for _, path := range slices.Sorted(maps.Keys(old.Files)) {
		if err := root.Remove(filepath.FromSlash(path)); err != nil {
			return err
		}
	}
	if err := root.Remove(bundleManifest); err != nil {
		return err
	}
	return Vendor(project, framework, language)
}
