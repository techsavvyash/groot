// Command pack builds the source payload used by standalone Groot binaries.
// Go module archives omit nested modules, including the Go runtime and Books.
// Regenerate from the repository root with go run ./internal/toolkit/cmd/pack.
package main

import (
	"archive/zip"
	"bytes"
	"fmt"
	"io/fs"
	"log"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/techsavvyash/groot/internal/filetree"
	"github.com/techsavvyash/groot/internal/starter"
)

const archivePath = "internal/toolkit/assets/toolkit.zip"

func main() {
	log.SetFlags(0)
	data, err := pack(".")
	if err != nil {
		log.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Dir(archivePath), 0755); err != nil {
		log.Fatal(err)
	}
	if err := os.WriteFile(archivePath, data, 0644); err != nil {
		log.Fatal(err)
	}
	fmt.Printf("Wrote %s (%d bytes)\n", archivePath, len(data))
}

func pack(source string) ([]byte, error) {
	root, err := os.OpenRoot(source)
	if err != nil {
		return nil, err
	}
	defer root.Close()
	files := make(map[string][]byte)
	add := func(name string) error {
		f, err := filetree.Read(root, filepath.FromSlash(name))
		if err != nil {
			return err
		}
		if !f.Exists() {
			return fmt.Errorf("missing toolkit file %s", name)
		}
		files[name] = f.Data
		return nil
	}
	for _, name := range []string{"package.json", "package-lock.json"} {
		if err := add(name); err != nil {
			return nil, err
		}
	}
	// Take only source files and build inputs. Local node_modules, build
	// outputs, test fixtures, credentials and dotfiles stay out of the CLI.
	for _, dir := range []string{"backends/typescript", "runtimes/typescript", "runtimes/typescript-storage", "runtimes/go"} {
		base := dir
		if dir != "runtimes/go" {
			for _, file := range []string{"package.json", "tsconfig.json", "tsconfig.build.json"} {
				if err := add(dir + "/" + file); err != nil {
					return nil, err
				}
			}
			base += "/src"
		}
		err := fs.WalkDir(root.FS(), base, func(path string, d fs.DirEntry, err error) error {
			if err != nil {
				return err
			}
			name := d.Name()
			if d.IsDir() {
				if strings.HasPrefix(name, ".") || name == "node_modules" || name == "vendor" || name == "testdata" {
					return fs.SkipDir
				}
				return nil
			}
			if strings.HasPrefix(name, ".") {
				return nil
			}
			if dir == "runtimes/go" {
				if !strings.HasSuffix(name, ".go") || strings.HasSuffix(name, "_test.go") {
					return nil
				}
			} else if !strings.HasSuffix(name, ".ts") {
				return nil
			}
			return add(path)
		})
		if err != nil {
			return nil, err
		}
	}
	for _, name := range []string{"go.mod", "go.sum", "storage/postgres.sql"} {
		if err := add("runtimes/go/" + name); err != nil {
			return nil, err
		}
	}

	// Reuse the source installer's manifest checks and exact file selection.
	tmp, err := os.MkdirTemp("", "groot-templates-")
	if err != nil {
		return nil, err
	}
	defer os.RemoveAll(tmp)
	if err := starter.Package(source, tmp); err != nil {
		return nil, err
	}
	if err := fs.WalkDir(os.DirFS(tmp), "examples", func(path string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		return add(path)
	}); err != nil {
		return nil, err
	}
	// Fixed order, modes and timestamps make the output independent of Git
	// checkout times, umask and the platform that packs a release.
	var data bytes.Buffer
	out := zip.NewWriter(&data)
	for _, name := range slices.Sorted(maps.Keys(files)) {
		header := zip.FileHeader{Name: name, Method: zip.Deflate}
		header.SetMode(0644)
		entry, err := out.CreateHeader(&header)
		if err != nil {
			return nil, err
		}
		if _, err := entry.Write(files[name]); err != nil {
			return nil, err
		}
	}
	if err := out.Close(); err != nil {
		return nil, err
	}
	return data.Bytes(), nil
}
