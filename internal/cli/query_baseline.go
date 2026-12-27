package cli

import (
	"bufio"
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"go/parser"
	"go/token"
	"go/version"
	"io"
	"io/fs"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"

	"github.com/techsavvyash/groot/internal/filetree"
	"github.com/techsavvyash/groot/internal/project"
	"github.com/techsavvyash/groot/internal/toolkit"
	"golang.org/x/mod/modfile"
)

type missingCommittedBaseline struct {
	commit      string
	allowSource bool
}

func (*missingCommittedBaseline) Error() string {
	return "Git reference has no IR snapshot; provide REF:PATH"
}

func baselineGit(args ...string) *exec.Cmd {
	cmd := exec.Command("git", args...)
	cmd.Env = append(os.Environ(), "GIT_NO_LAZY_FETCH=1", "GIT_TERMINAL_PROMPT=0", "GIT_OPTIONAL_LOCKS=0", "GIT_NO_REPLACE_OBJECTS=1")
	return cmd
}

func baselinePrefix() (string, error) {
	data, err := baselineGit("rev-parse", "--show-prefix").Output()
	if err != nil {
		return "", errors.New("unable to locate project inside the Git repository")
	}
	prefix := strings.TrimSuffix(string(data), "\n")
	if prefix != "" && (!strings.HasSuffix(prefix, "/") || !safeBaselinePath(strings.TrimSuffix(prefix, "/"))) {
		return "", errors.New("unsafe project path inside the Git repository")
	}
	return prefix, nil
}

func safeBaselinePath(path string) bool {
	if !filepath.IsLocal(path) || filepath.Clean(path) != path || path == "." || strings.Contains(path, "\\") {
		return false
	}
	for _, part := range strings.Split(path, "/") {
		if strings.EqualFold(part, ".git") {
			return false
		}
	}
	return true
}

func inspectCommittedBaseline(commit string) (map[string]any, error) {
	model, err := inspectHistoricalProject(commit)
	if err != nil {
		return nil, fmt.Errorf("cannot inspect committed Groot source offline: %w; provide a committed IR snapshot with REF:PATH", err)
	}
	return model, nil
}

func inspectHistoricalProject(commit string) (map[string]any, error) {
	prefix, err := baselinePrefix()
	if err != nil {
		return nil, err
	}
	stage, err := os.MkdirTemp("", "groot-diff-baseline-")
	if err != nil {
		return nil, err
	}
	defer os.RemoveAll(stage)
	root, err := os.OpenRoot(stage)
	if err != nil {
		return nil, err
	}
	defer root.Close()
	if err := extractHistoricalSource(root, commit, prefix); err != nil {
		return nil, err
	}
	return inspectOfflineSource(root, stage)
}

func inspectCurrentSourceBaseline() (map[string]any, error) {
	stage, err := os.MkdirTemp("", "groot-diff-current-")
	if err != nil {
		return nil, err
	}
	defer os.RemoveAll(stage)
	snapshot, err := os.OpenRoot(stage)
	if err != nil {
		return nil, err
	}
	defer snapshot.Close()
	current, err := os.OpenRoot(".")
	if err != nil {
		return nil, err
	}
	defer current.Close()
	if err := copyCurrentBaselineSource(current, snapshot); err != nil {
		return nil, fmt.Errorf("cannot snapshot current Groot source for offline inspection: %w", err)
	}
	model, err := inspectOfflineSource(snapshot, stage)
	if err != nil {
		return nil, fmt.Errorf("cannot inspect current Groot source offline: %w", err)
	}
	return model, nil
}

func copyCurrentBaselineSource(current, snapshot *os.Root) error {
	stageInfo, err := snapshot.Stat(".")
	if err != nil {
		return err
	}
	var total int64
	return fs.WalkDir(current.FS(), ".", func(path string, entry fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if path == "." {
			return nil
		}
		transient := strings.HasPrefix(path, ".groot/") &&
			path != ".groot/runtime" && !strings.HasPrefix(path, ".groot/runtime/")
		if entry.Name() == ".git" || entry.Name() == "node_modules" || path == "dist" || transient {
			if entry.IsDir() {
				return fs.SkipDir
			}
			return nil
		}
		if !safeBaselinePath(filepath.FromSlash(path)) {
			return fmt.Errorf("unsafe project path %q", path)
		}
		if entry.IsDir() {
			info, err := entry.Info()
			if err != nil {
				return err
			}
			// TMPDIR may itself be inside the working tree.
			if os.SameFile(info, stageInfo) {
				return fs.SkipDir
			}
			return snapshot.MkdirAll(path, 0700)
		}
		if path == "service" || entry.Name() == ".env" || strings.HasPrefix(entry.Name(), ".env.") {
			return nil
		}
		info, err := entry.Info()
		if err != nil {
			return err
		}
		if !info.Mode().IsRegular() {
			return fmt.Errorf("unsafe project file %q: expected a regular file", path)
		}
		if info.Size() > 32<<20 || total > (128<<20)-info.Size() {
			return errors.New("current source exceeds the offline baseline size limit")
		}
		file, err := filetree.Read(current, path)
		if err != nil {
			return err
		}
		if !file.Exists() || int64(len(file.Data)) != info.Size() {
			return fmt.Errorf("%s changed while taking the current source snapshot", path)
		}
		total += info.Size()
		return snapshot.WriteFile(path, file.Data, 0600)
	})
}

func inspectOfflineSource(root *os.Root, stage string) (map[string]any, error) {
	manifestFile, err := filetree.Read(root, "groot.yaml")
	if err != nil || !manifestFile.Exists() {
		return nil, errors.New("missing groot.yaml in the source snapshot")
	}
	manifest, err := project.Load(stage)
	if err != nil {
		return nil, err
	}
	framework, err := toolkit.FindOffline(manifest.Language)
	if err != nil {
		return nil, err
	}
	if manifest.Language == "go" {
		err = historicalGoModules(root)
	} else {
		err = historicalTypeScriptDependencies(root, stage)
		if err == nil {
			err = verifyHistoricalTypeScriptPaths(framework, stage)
		}
	}
	if err != nil {
		return nil, err
	}
	cli, err := os.Executable()
	if err != nil {
		return nil, err
	}
	cmd := exec.Command(cli, "inspect", "--full", "--json")
	cmd.Dir, cmd.Env = stage, append(baselineInspectionEnv(manifest.Language), "GROOT_FRAMEWORK="+framework)
	raw, err := cmd.Output()
	if err != nil {
		var failure *exec.ExitError
		if errors.As(err, &failure) && len(failure.Stderr) != 0 {
			detail := strings.ReplaceAll(strings.TrimSpace(string(failure.Stderr)), stage, "<baseline>")
			return nil, fmt.Errorf("static inspection failed: %s", detail)
		}
		return nil, errors.New("static inspection failed with the committed source and installed dependencies")
	}
	return decodeInspection(raw, manifest.Name, manifest.Language)
}

type historicalBlob struct {
	path, hash string
	size       int64
	mode       os.FileMode
}

func extractHistoricalSource(root *os.Root, commit, prefix string) error {
	args := []string{"ls-tree", "--full-tree", "-r", "-l", "-z", commit}
	if prefix != "" {
		args = append(args, "--", ":(top,literal)"+strings.TrimSuffix(prefix, "/"))
	}
	entries, err := baselineGit(args...).Output()
	if err != nil {
		return errors.New("unable to read the committed Git tree")
	}
	var files []historicalBlob
	var total int64
	for _, record := range bytes.Split(bytes.TrimSuffix(entries, []byte{0}), []byte{0}) {
		if len(record) == 0 {
			continue
		}
		fields, original, ok := strings.Cut(string(record), "\t")
		labels := strings.Fields(fields)
		path, hasPrefix := strings.CutPrefix(original, prefix)
		if !ok || !hasPrefix || !safeBaselinePath(path) || len(labels) != 4 || labels[1] != "blob" ||
			(labels[0] != "100644" && labels[0] != "100755") {
			return fmt.Errorf("unsupported link, submodule or unsafe path in committed tree: %q", original)
		}
		size, err := strconv.ParseInt(labels[3], 10, 64)
		if err != nil || size < 0 || size > 32<<20 || total > (128<<20)-size {
			return errors.New("committed source exceeds the offline baseline size limit")
		}
		total += size
		mode := os.FileMode(0600)
		if labels[0] == "100755" {
			mode = 0700
		}
		files = append(files, historicalBlob{path, labels[2], size, mode})
	}
	var hashes strings.Builder
	for _, file := range files {
		hashes.WriteString(file.hash + "\n")
	}
	cmd := baselineGit("cat-file", "--batch")
	cmd.Stdin = strings.NewReader(hashes.String())
	pipe, err := cmd.StdoutPipe()
	if err != nil {
		return err
	}
	if err := cmd.Start(); err != nil {
		return err
	}
	reader := bufio.NewReader(pipe)
	extractErr := readHistoricalBlobs(root, reader, files)
	if extractErr != nil {
		_ = cmd.Process.Kill()
	}
	waitErr := cmd.Wait()
	if extractErr != nil {
		return extractErr
	}
	return waitErr
}

func readHistoricalBlobs(root *os.Root, reader *bufio.Reader, files []historicalBlob) error {
	for _, file := range files {
		header, err := reader.ReadString('\n')
		if err != nil || strings.TrimSuffix(header, "\n") != fmt.Sprintf("%s blob %d", file.hash, file.size) {
			return errors.New("unable to read a committed source blob without fetching")
		}
		raw := make([]byte, file.size)
		if _, err := io.ReadFull(reader, raw); err != nil {
			return err
		}
		if separator, err := reader.ReadByte(); err != nil || separator != '\n' {
			return errors.New("invalid committed source blob")
		}
		if err := root.MkdirAll(filepath.Dir(file.path), 0700); err != nil {
			return err
		}
		output, err := root.OpenFile(file.path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, file.mode)
		if err != nil {
			return err
		}
		_, err = output.Write(raw)
		if err := errors.Join(err, output.Close()); err != nil {
			return err
		}
	}
	return nil
}

func historicalGoModules(root *os.Root) error {
	if err := toolkit.VerifyBundle(root, "go"); err != nil {
		return err
	}
	return filepath.WalkDir(root.Name(), func(path string, entry os.DirEntry, err error) error {
		if err != nil || entry.IsDir() {
			return err
		}
		switch {
		case entry.Name() == "go.mod":
			data, err := os.ReadFile(path)
			if err != nil {
				return err
			}
			module, err := modfile.Parse("go.mod", data, nil)
			if err != nil {
				return err
			}
			for _, replacement := range module.Replace {
				if replacement.New.Version != "" {
					continue
				}
				target := filepath.Join(filepath.Dir(path), replacement.New.Path)
				relative, err := filepath.Rel(root.Name(), target)
				if err != nil || filepath.IsAbs(replacement.New.Path) || !filepath.IsLocal(relative) {
					return errors.New("historical Go module has an external local replacement")
				}
			}
		case strings.HasSuffix(entry.Name(), ".go"):
			file, err := parser.ParseFile(token.NewFileSet(), path, nil, parser.ImportsOnly)
			if err != nil {
				return err
			}
			for _, item := range file.Imports {
				imported, _ := strconv.Unquote(item.Path.Value)
				if imported == "C" {
					return errors.New("historical cgo source requires a committed IR snapshot")
				}
			}
		}
		return nil
	})
}

func historicalTypeScriptDependencies(root *os.Root, stage string) error {
	current, err := os.OpenRoot(".")
	if err != nil {
		return err
	}
	defer current.Close()
	for _, name := range []string{"package.json", "package-lock.json", ".groot/runtime/manifest.json"} {
		before, err := filetree.Read(root, name)
		if err != nil || !before.Exists() {
			return fmt.Errorf("historical Effect app requires committed %s", name)
		}
		installed, err := filetree.Read(current, name)
		if err != nil || !bytes.Equal(before.Data, installed.Data) {
			return fmt.Errorf("historical Effect dependency pin differs from installed project: %s", name)
		}
	}
	for _, project := range []*os.Root{root, current} {
		if err := toolkit.VerifyBundle(project, "typescript"); err != nil {
			return err
		}
	}
	if err := historicalTSConfig(root); err != nil {
		return err
	}
	return linkHistoricalNodeModules(root, current, stage)
}

const historicalTypeScriptPaths = `
const fs = require("node:fs")
const path = require("node:path")
const [framework, root] = process.argv.slice(1)
const ts = require(require.resolve("typescript", { paths: [framework] }))
function visit(dir) {
  for (const item of fs.readdirSync(dir, { withFileTypes: true })) {
    const file = path.join(dir, item.name)
    if (item.isDirectory() && item.name !== "node_modules") visit(file)
    if (!item.isFile() || !/\.(?:[cm]?ts|tsx|[cm]?js|jsx)$/.test(item.name)) continue
    const references = ts.preProcessFile(fs.readFileSync(file, "utf8"), true, true)
    for (const ref of [...references.importedFiles, ...references.referencedFiles, ...references.typeReferenceDirectives]) {
      const name = ref.fileName.replaceAll("\\", "/")
      if (path.isAbsolute(name) || path.win32.isAbsolute(name) || name.startsWith("file:")) process.exit(1)
      if (name.startsWith(".") || references.referencedFiles.includes(ref)) {
        const relative = path.relative(root, path.resolve(dir, name))
        if (relative === ".." || relative.startsWith(".." + path.sep)) process.exit(1)
      }
    }
  }
}
visit(root)
`

func verifyHistoricalTypeScriptPaths(framework, stage string) error {
	cmd := exec.Command("node", "-e", historicalTypeScriptPaths, framework, stage)
	cmd.Dir, cmd.Env = stage, baselineInspectionEnv("typescript")
	if err := cmd.Run(); err != nil {
		return errors.New("historical TypeScript source references files outside the committed project or cannot be verified")
	}
	return nil
}

func historicalTSConfig(root *os.Root) error {
	configuration, err := filetree.Read(root, "tsconfig.json")
	if err != nil {
		return err
	}
	var parsed struct {
		Extends, References     json.RawMessage
		CompilerOptions         map[string]json.RawMessage
		Files, Include, Exclude []string
	}
	if !configuration.Exists() || json.Unmarshal(configuration.Data, &parsed) != nil {
		return errors.New("historical TypeScript project requires a standalone JSON tsconfig")
	}
	if len(parsed.Extends) != 0 || len(parsed.References) != 0 {
		return errors.New("historical TypeScript project uses external configuration or project references")
	}
	for _, key := range []string{"paths", "baseUrl", "rootDirs", "typeRoots", "plugins"} {
		if parsed.CompilerOptions[key] != nil {
			return fmt.Errorf("historical TypeScript configuration uses unsupported dependency option %s", key)
		}
	}
	for _, patterns := range [][]string{parsed.Files, parsed.Include, parsed.Exclude} {
		for _, pattern := range patterns {
			if !filepath.IsLocal(pattern) || slices.Contains(strings.Split(filepath.ToSlash(pattern), "/"), "..") {
				return errors.New("historical TypeScript configuration reaches outside the project")
			}
		}
	}
	return nil
}

func linkHistoricalNodeModules(root, current *os.Root, stage string) error {
	lock, err := filetree.Read(root, "package-lock.json")
	if err != nil {
		return err
	}
	var data struct {
		Packages map[string]struct {
			Version, Resolved string
			Link, Optional    bool
		}
	}
	if err := json.Unmarshal(lock.Data, &data); err != nil || len(data.Packages) == 0 {
		return errors.New("invalid historical npm dependency lock")
	}
	if err := filetree.CheckDirectory(current, "node_modules"); err != nil {
		return err
	}
	for _, path := range slices.Sorted(maps.Keys(data.Packages)) {
		pkg := data.Packages[path]
		if path == "" || path == ".groot/runtime/typescript" || path == ".groot/runtime/typescript/storage" {
			continue
		}
		if !safeBaselinePath(path) || !strings.HasPrefix(path, "node_modules/") {
			return errors.New("historical npm lock references a nonlocal package")
		}
		nested := strings.Contains(strings.TrimPrefix(path, "node_modules/"), "/node_modules/")
		var target string
		if pkg.Link {
			if nested {
				return errors.New("historical npm lock contains a nested local link")
			}
			switch path {
			case "node_modules/@groot/typescript-runtime":
				target = ".groot/runtime/typescript"
			case "node_modules/@groot/typescript-storage":
				target = ".groot/runtime/typescript/storage"
			default:
				return fmt.Errorf("historical npm lock uses an unsupported local link: %s", path)
			}
			if pkg.Resolved != target {
				return fmt.Errorf("historical npm lock uses an unsafe runtime link: %s", path)
			}
			installed, err := current.Readlink(path)
			if err != nil || filepath.IsAbs(installed) ||
				filepath.Clean(filepath.Join(filepath.Dir(path), installed)) != filepath.FromSlash(target) {
				return fmt.Errorf("installed TypeScript runtime link differs from the verified lock: %s", path)
			}
			target, err = filepath.Rel(filepath.Join(stage, filepath.Dir(path)), filepath.Join(stage, target))
			if err != nil {
				return err
			}
		} else {
			if strings.HasPrefix(pkg.Resolved, "file:") || strings.HasPrefix(pkg.Resolved, "git") {
				return fmt.Errorf("historical npm lock uses a nonregistry dependency: %s", path)
			}
			installed, err := filetree.Read(current, filepath.Join(path, "package.json"))
			if err != nil {
				return err
			}
			if !installed.Exists() && pkg.Optional {
				continue
			}
			var version struct{ Version string }
			if !installed.Exists() || json.Unmarshal(installed.Data, &version) != nil || version.Version != pkg.Version {
				return fmt.Errorf("installed npm dependency differs from historical lock: %s", path)
			}
			target = filepath.Join(current.Name(), path)
			target, err = filepath.Abs(target)
			if err != nil {
				return err
			}
		}
		if nested {
			continue
		}
		if err := root.MkdirAll(filepath.Dir(path), 0700); err != nil {
			return err
		}
		if err := root.Symlink(target, path); err != nil {
			return err
		}
	}
	return nil
}

func baselineInspectionEnv(language string) []string {
	env := []string{"GOPROXY=off", "GOSUMDB=off", "GONOPROXY=none", "GOTOOLCHAIN=local", "GOWORK=off",
		"GOENV=off", "GOFLAGS=-mod=readonly", "GOPACKAGESDRIVER=off", "CGO_ENABLED=0"}
	blocked := strings.Fields("GOPROXY GOSUMDB GONOPROXY GONOSUMDB GOPRIVATE GOTOOLCHAIN GOWORK GOENV GOFLAGS GOPACKAGESDRIVER GOCACHEPROG CGO_ENABLED NODE_OPTIONS NODE_PATH GROOT_FRAMEWORK")
	for _, variable := range os.Environ() {
		name, _, _ := strings.Cut(variable, "=")
		if !slices.Contains(blocked, name) {
			env = append(env, variable)
		}
	}
	if language == "go" {
		if goroot := installedBaselineGoRoot(env); goroot != "" {
			bin := filepath.Join(goroot, "bin")
			env = append(env, "PATH="+bin+string(os.PathListSeparator)+os.Getenv("PATH"), "GOROOT="+goroot)
		}
	}
	return env
}

func installedBaselineGoRoot(env []string) string {
	isInstalled := func(root string) bool {
		if !filepath.IsAbs(root) {
			return false
		}
		program := "go"
		if runtime.GOOS == "windows" {
			program += ".exe"
		}
		info, err := os.Stat(filepath.Join(root, "bin", program))
		return err == nil && info.Mode().IsRegular()
	}
	if root := runtime.GOROOT(); isInstalled(root) {
		return root
	}
	// Installed -trimpath binaries can omit GOROOT. Query only the local
	// launcher outside the project, then use an already extracted compiler.
	if !version.IsValid(runtime.Version()) {
		return ""
	}
	cmd := exec.Command("go", "env", "GOMODCACHE")
	cmd.Dir, cmd.Env = os.TempDir(), env
	data, err := cmd.Output()
	if err != nil {
		return ""
	}
	cache := strings.TrimSpace(string(data))
	root := filepath.Join(cache, "golang.org", "toolchain@v0.0.1-"+runtime.Version()+"."+runtime.GOOS+"-"+runtime.GOARCH)
	if isInstalled(root) {
		return root
	}
	return ""
}
