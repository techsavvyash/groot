package toolkit

import (
	"archive/zip"
	"bytes"
	_ "embed"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"strings"
)

//go:embed assets/toolkit.zip
var toolkitArchive []byte

func embeddedToolkit(kind string, prepare bool) (string, error) {
	cache, err := os.UserCacheDir()
	if err != nil {
		return "", fmt.Errorf("locate Groot toolkit cache: %w", err)
	}
	if prepare {
		if err := os.MkdirAll(cache, 0700); err != nil {
			return "", err
		}
	}
	cache, err = filepath.Abs(cache)
	if err != nil {
		return "", err
	}
	build := func(dir string) error { return nil }
	if kind == "typescript" {
		build = prepareTypeScriptToolkit
	}
	return cachedToolkit(cache, toolkitArchive, kind, prepare, build)
}

func cachedToolkit(cache string, archive []byte, kind string, prepare bool, build func(string) error) (string, error) {
	namespace := filepath.Join(cache, "groot-toolkit-v1")
	if prepare {
		if err := os.Mkdir(namespace, 0700); err != nil && !errors.Is(err, os.ErrExist) {
			return "", err
		}
	}
	info, err := os.Lstat(namespace)
	if !prepare && errors.Is(err, os.ErrNotExist) {
		return "", missingTypeScriptCache()
	}
	if err != nil {
		return "", err
	}
	if !info.IsDir() || info.Mode().Perm()&0077 != 0 {
		return "", fmt.Errorf("Groot toolkit cache at %s must be a private directory. Move this cache directory aside and retry", namespace)
	}
	key := digest(archive) + "-" + kind
	target := filepath.Join(namespace, key)
	if exists, err := cachedToolkitReady(target, kind, archive); exists || err != nil {
		return target, err
	}
	if !prepare {
		return "", missingTypeScriptCache()
	}
	unlock, err := lockToolkitCache(namespace, key)
	if err != nil {
		return "", err
	}
	defer unlock()
	if exists, err := cachedToolkitReady(target, kind, archive); exists || err != nil {
		return target, err
	}
	stage, err := os.MkdirTemp(namespace, ".prepare-")
	if err != nil {
		return "", err
	}
	defer os.RemoveAll(stage)
	if err := unpackToolkit(stage, archive); err != nil {
		return "", fmt.Errorf("extract embedded Groot toolkit: %w", err)
	}
	if err := build(stage); err != nil {
		return "", err
	}
	if kind == "typescript" {
		if err := recordToolkitDist(stage); err != nil {
			return "", err
		}
	}
	if _, err := cachedToolkitReady(stage, kind, archive); err != nil {
		return "", err
	}
	if err := os.Rename(stage, target); err != nil {
		// A concurrent publisher on systems without file locks may win.
		if exists, checkErr := cachedToolkitReady(target, kind, archive); exists && checkErr == nil {
			return target, nil
		}
		return "", fmt.Errorf("publish Groot toolkit cache: %w", err)
	}
	return target, nil
}

func missingTypeScriptCache() error {
	return errors.New("the embedded TypeScript toolkit is not prepared. Run groot check in a TypeScript project before comparing historical sources")
}

func cachedToolkitReady(dir, kind string, payload []byte) (bool, error) {
	info, err := os.Lstat(dir)
	if errors.Is(err, os.ErrNotExist) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	invalid := func(reason error) error {
		return fmt.Errorf("invalid Groot toolkit cache at %s. Move this cache entry aside and retry: %w", dir, reason)
	}
	if !info.IsDir() || info.Mode().Perm()&0077 != 0 {
		return false, invalid(errors.New("expected a private directory"))
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		return false, invalid(err)
	}
	defer root.Close()
	if err := verifyToolkitSource(root, kind, payload); err != nil {
		return false, invalid(err)
	}
	if kind == "typescript" {
		if err := verifyToolkitDist(root); err != nil {
			return false, invalid(err)
		}
	}
	return true, nil
}

func unpackToolkit(dir string, payload []byte) error {
	archive, err := zip.NewReader(bytes.NewReader(payload), int64(len(payload)))
	if err != nil {
		return err
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		return err
	}
	defer root.Close()
	seen := map[string]string{}
	var total uint64
	for _, entry := range archive.File {
		name := entry.Name
		if !fs.ValidPath(name) || name == "." || strings.ContainsAny(name, "\\:") || !entry.Mode().IsRegular() {
			return errors.New("invalid file in the embedded toolkit archive")
		}
		// Reject case aliases, including aliased directory prefixes.
		for prefix := name; prefix != "."; prefix = path.Dir(prefix) {
			lower := strings.ToLower(prefix)
			if previous, ok := seen[lower]; ok && previous != prefix {
				return errors.New("case-conflicting paths in the embedded toolkit archive")
			}
			seen[lower] = prefix
		}
		if entry.UncompressedSize64 > 32<<20 || total > 64<<20-entry.UncompressedSize64 {
			return errors.New("embedded toolkit archive exceeds the extraction limit")
		}
		total += entry.UncompressedSize64
		if err := root.MkdirAll(filepath.FromSlash(path.Dir(name)), 0755); err != nil {
			return err
		}
		if err := unpackFile(root, entry); err != nil {
			return err
		}
	}
	return nil
}

func unpackFile(root *os.Root, entry *zip.File) error {
	source, err := entry.Open()
	if err != nil {
		return err
	}
	defer source.Close()
	dest, err := root.OpenFile(filepath.FromSlash(entry.Name), os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0644)
	if err != nil {
		return err
	}
	_, copyErr := io.Copy(dest, source)
	return errors.Join(copyErr, dest.Close())
}

func prepareTypeScriptToolkit(dir string) error {
	if _, err := exec.LookPath("node"); err != nil {
		return errors.New("the TypeScript toolkit requires Node.js 22.19 or newer and npm")
	}
	if _, err := exec.LookPath("npm"); err != nil {
		return errors.New("the TypeScript toolkit requires npm")
	}
	for _, args := range [][]string{
		{"ci", "--workspaces", "--include-workspace-root=false", "--include=dev", "--ignore-scripts", "--no-audit", "--no-fund"},
		{"run", "build", "--workspace", "@groot/typescript-runtime"},
		{"run", "build", "--workspace", "@groot/typescript-storage"},
	} {
		cmd := exec.Command("npm", args...)
		cmd.Dir = dir
		if out, err := cmd.CombinedOutput(); err != nil {
			return fmt.Errorf("prepare TypeScript toolkit (npm %s): %w\n%s", strings.Join(args, " "), err, strings.TrimSpace(string(out)))
		}
	}
	return nil
}
