// Package source loads type-checked packages for Groot's Go source readers.
package source

import (
	"errors"
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"

	"golang.org/x/tools/go/packages"
)

const moduleHint = "check go.mod and run go mod tidy"

// Load guards against package discovery returning an empty or partial result
// without an error. Callers inspect Package.Errors in their own context.
func Load(root string, patterns ...string) ([]*packages.Package, error) {
	return load(&packages.Config{Dir: root, Mode: packages.LoadSyntax}, patterns)
}

// LoadCaptured returns project source bytes corresponding to the typed syntax.
// Export uses them to construct a source overlay without rereading edited files.
func LoadCaptured(root string, patterns ...string) ([]*packages.Package, map[string][]byte, error) {
	sources := make(map[string][]byte)
	var lock sync.Mutex
	conf := &packages.Config{Dir: root, Mode: packages.LoadSyntax}
	conf.ParseFile = func(files *token.FileSet, filename string, data []byte) (*ast.File, error) {
		if data == nil {
			var err error
			data, err = os.ReadFile(filename)
			if err != nil {
				return nil, err
			}
		}
		if relative, err := filepath.Rel(root, filename); err == nil && filepath.IsLocal(relative) {
			lock.Lock()
			sources[filename] = slices.Clone(data)
			lock.Unlock()
		}
		return parser.ParseFile(files, filename, data, parser.AllErrors)
	}
	pkgs, err := load(conf, patterns)
	return pkgs, sources, err
}

func load(conf *packages.Config, patterns []string) ([]*packages.Package, error) {
	if len(patterns) == 0 {
		return nil, nil
	}
	root := conf.Dir
	pkgs, err := packages.Load(conf, patterns...)
	if err != nil {
		return nil, fmt.Errorf("load Go packages: %s", moduleHint)
	}
	if len(pkgs) == 0 {
		return nil, errors.New("no Go packages loaded; " + moduleHint)
	}
	for _, pattern := range patterns {
		if pattern == "./..." {
			continue
		}
		if !slices.ContainsFunc(pkgs, func(pkg *packages.Package) bool {
			if !strings.HasPrefix(pattern, "./") {
				return pkg.PkgPath == pattern
			}
			suffix, subtree := strings.CutSuffix(strings.TrimPrefix(pattern, "./"), "/...")
			directory := filepath.Join(root, filepath.FromSlash(suffix))
			return slices.ContainsFunc(pkg.GoFiles, func(file string) bool {
				if subtree {
					relative, err := filepath.Rel(directory, file)
					return err == nil && filepath.IsLocal(relative)
				}
				return filepath.Dir(file) == directory
			})
		}) {
			return nil, fmt.Errorf("Go package %s was not loaded; %s", pattern, moduleHint)
		}
	}
	return pkgs, nil
}

// Ready checks package metadata needed for static extraction.
func Ready(pkg *packages.Package) error {
	if pkg.Types == nil || pkg.TypesInfo == nil || pkg.Fset == nil {
		return fmt.Errorf("Go package %s has incomplete source information; %s", pkg.PkgPath, moduleHint)
	}
	return nil
}
