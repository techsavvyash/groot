// Package source loads type-checked packages for Groot's Go source readers.
package source

import (
	"errors"
	"fmt"
	"path/filepath"
	"slices"
	"strings"

	"golang.org/x/tools/go/packages"
)

const moduleHint = "check go.mod and run go mod tidy"

// Load guards against package discovery returning an empty or partial result
// without an error. Callers inspect Package.Errors in their own context.
func Load(root string, patterns ...string) ([]*packages.Package, error) {
	if len(patterns) == 0 {
		return nil, nil
	}
	pkgs, err := packages.Load(&packages.Config{Dir: root, Mode: packages.LoadSyntax}, patterns...)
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
			directory := filepath.Join(root, filepath.FromSlash(strings.TrimPrefix(pattern, "./")))
			return slices.ContainsFunc(pkg.GoFiles, func(file string) bool {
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
