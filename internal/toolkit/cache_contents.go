package toolkit

import (
	"archive/zip"
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"maps"
	"os"
	"path"
)

const toolkitDistManifest = ".groot-toolkit-dist.json"

func verifyToolkitSource(root *os.Root, kind string, payload []byte) error {
	archive, err := zip.NewReader(bytes.NewReader(payload), int64(len(payload)))
	if err != nil {
		return err
	}
	expected := make(map[string]*zip.File, len(archive.File))
	dirs := map[string]bool{".": true}
	for _, file := range archive.File {
		expected[file.Name] = file
		for parent := path.Dir(file.Name); !dirs[parent]; parent = path.Dir(parent) {
			dirs[parent] = true
		}
	}
	err = fs.WalkDir(root.FS(), ".", func(name string, entry fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if kind == "typescript" {
			switch name {
			case "node_modules", "backends/typescript/node_modules", "runtimes/typescript/node_modules",
				"runtimes/typescript-storage/node_modules", "runtimes/typescript/dist", "runtimes/typescript-storage/dist":
				// npm owns the dependency trees and uses links internally.
				// Verify the two generated dist trees separately.
				if entry.IsDir() {
					return fs.SkipDir
				}
			case toolkitDistManifest:
				if entry.Type().IsRegular() {
					return nil
				}
			}
		}
		if entry.IsDir() && dirs[name] {
			return nil
		}
		file, ok := expected[name]
		if !ok || !entry.Type().IsRegular() {
			return fmt.Errorf("unexpected toolkit path %s", name)
		}
		if err := verifyArchiveFile(root, file, entry); err != nil {
			return err
		}
		delete(expected, name)
		return nil
	})
	if err != nil {
		return err
	}
	for _, file := range archive.File {
		if _, missing := expected[file.Name]; missing {
			return fmt.Errorf("missing toolkit file %s", file.Name)
		}
	}
	return nil
}

func verifyArchiveFile(root *os.Root, file *zip.File, entry fs.DirEntry) error {
	info, err := entry.Info()
	if err != nil {
		return err
	}
	if uint64(info.Size()) == file.UncompressedSize64 {
		source, err := file.Open()
		if err != nil {
			return err
		}
		want, err := io.ReadAll(source)
		source.Close()
		if err != nil {
			return err
		}
		got, err := readToolkitFile(root, file.Name, int64(len(want)))
		if err != nil {
			return err
		}
		if bytes.Equal(got, want) {
			return nil
		}
	}
	return fmt.Errorf("modified toolkit file %s", file.Name)
}

func recordToolkitDist(stage string) error {
	root, err := os.OpenRoot(stage)
	if err != nil {
		return err
	}
	defer root.Close()
	files, err := toolkitDistFiles(root)
	if err != nil {
		return err
	}
	data, err := json.Marshal(files)
	if err != nil {
		return err
	}
	file, err := root.OpenFile(toolkitDistManifest, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	if err != nil {
		return err
	}
	_, err = file.Write(data)
	return errors.Join(err, file.Close())
}

func verifyToolkitDist(root *os.Root) error {
	for _, name := range []string{"node_modules/typescript", "node_modules/typescript/package.json"} {
		info, err := root.Lstat(name)
		if err != nil || name == "node_modules/typescript" && !info.IsDir() ||
			name == "node_modules/typescript/package.json" && !info.Mode().IsRegular() {
			return fmt.Errorf("missing or invalid TypeScript dependency at %s", name)
		}
	}
	data, err := readToolkitFile(root, toolkitDistManifest, 1<<20)
	if err != nil {
		return err
	}
	var want map[string]string
	if err := json.Unmarshal(data, &want); err != nil {
		return errors.New("invalid TypeScript toolkit output manifest")
	}
	got, err := toolkitDistFiles(root)
	if err != nil {
		return err
	}
	if !maps.Equal(got, want) {
		return errors.New("TypeScript toolkit output differs from its local manifest")
	}
	return nil
}

func toolkitDistFiles(root *os.Root) (map[string]string, error) {
	files := map[string]string{}
	for _, dir := range []string{"runtimes/typescript/dist", "runtimes/typescript-storage/dist"} {
		err := fs.WalkDir(root.FS(), dir, func(name string, entry fs.DirEntry, err error) error {
			if err != nil {
				return err
			}
			if entry.IsDir() {
				return nil
			}
			if !entry.Type().IsRegular() {
				return fmt.Errorf("unexpected TypeScript toolkit output at %s", name)
			}
			data, err := readToolkitFile(root, name, 32<<20)
			if err != nil {
				return err
			}
			files[name] = digest(data)
			return nil
		})
		if err != nil {
			return nil, err
		}
		for _, name := range []string{"index.js", "index.d.ts"} {
			if _, ok := files[path.Join(dir, name)]; !ok {
				return nil, fmt.Errorf("incomplete TypeScript toolkit output at %s", dir)
			}
		}
	}
	return files, nil
}

func readToolkitFile(root *os.Root, name string, limit int64) ([]byte, error) {
	info, err := root.Lstat(name)
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() || info.Size() > limit {
		return nil, fmt.Errorf("invalid toolkit file %s", name)
	}
	file, err := root.Open(name)
	if err != nil {
		return nil, err
	}
	defer file.Close()
	data, err := io.ReadAll(io.LimitReader(file, limit+1))
	if int64(len(data)) > limit {
		return nil, fmt.Errorf("toolkit file exceeds size limit: %s", name)
	}
	return data, err
}
