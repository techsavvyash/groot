// Package check enforces import boundaries for the active Go build.
package check

import (
	"bytes"
	"encoding/json"
	"fmt"
	"go/parser"
	"go/token"
	"maps"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"

	"github.com/techsavvyash/groot/backends/go/declarations"
	"github.com/techsavvyash/groot/backends/go/source"
)

type Diagnostic struct {
	Rule        string   `json:"rule"`
	File        string   `json:"file"`
	Line        int      `json:"line"`
	Column      int      `json:"column"`
	Chain       []string `json:"chain"`
	Remediation string   `json:"remediation"`
}

func (d Diagnostic) String() string {
	return fmt.Sprintf("%s %s:%d:%d %s\n%s", d.Rule, d.File, d.Line, d.Column, strings.Join(d.Chain, " → "), d.Remediation)
}

type pkg struct {
	Dir, ImportPath, Name      string
	Imports, GoFiles, CgoFiles []string
	Module                     *struct {
		Path string
		Main bool
	}
}

type layer struct {
	feature, name string
}

func (p pkg) local() bool { return p.Module != nil && p.Module.Main }

func (p pkg) layer() layer {
	if !p.local() {
		return layer{}
	}
	path := strings.TrimPrefix(p.ImportPath, p.Module.Path+"/")
	parts := strings.Split(path, "/")
	for i, part := range parts {
		if part != "internal" || i+2 >= len(parts) {
			continue
		}
		name := parts[i+2]
		switch name {
		case "domain", "app":
		case "ports", "adapters":
			if i+3 >= len(parts) || (parts[i+3] != "inbound" && parts[i+3] != "outbound") {
				continue
			}
			name += "/" + parts[i+3]
		default:
			continue
		}
		return layer{strings.Join(parts[:i+2], "/"), name}
	}
	return layer{}
}

var fixes = map[string]string{
	"domain":            "Keep domain rules pure. Move I/O to an adapter and pass values into the domain.",
	"app":               "Depend on a port and bind its implementation in the module.",
	"ports/inbound":     "Describe the use case using domain values and context.",
	"ports/outbound":    "Describe the storage contract using domain values and context.",
	"adapters/inbound":  "Call an inbound port. Keep concrete services and storage in the composition root.",
	"adapters/outbound": "Implement the outbound port using domain values and provider libraries.",
}

func (l layer) allows(path string, target pkg) bool {
	adapter := strings.HasPrefix(l.name, "adapters/")
	// Examples built inside Groot itself resolve presentation helpers as
	// local packages too.
	if l.name == "adapters/inbound" {
		switch path {
		case "github.com/techsavvyash/groot/runtimes/go/httpx", "github.com/techsavvyash/groot/runtimes/go/mcpx":
			return true
		}
	}
	if target.local() {
		dst := target.layer()
		if dst.feature != l.feature {
			return false
		}
		if dst.name == "domain" || dst.name == l.name {
			return true
		}
		switch l.name {
		case "app":
			return strings.HasPrefix(dst.name, "ports/")
		case "adapters/inbound":
			return dst.name == "ports/inbound"
		case "adapters/outbound":
			return dst.name == "ports/outbound"
		}
		return false
	}
	if adapter {
		return l.name != "adapters/inbound" || (path != "database/sql" && path != "database/sql/driver")
	}
	switch path {
	case "errors", "fmt", "math", "math/big", "math/bits", "strings", "strconv", "slices", "maps", "cmp", "sort", "unicode", "unicode/utf8", "bytes", "regexp", "time":
		return true
	case "context":
		return l.name != "domain"
	}
	return false
}

// Follow unclassified project helpers to show the dependency they hide.
// A helper outside the allowed layers is rejected even if it has no imports.
func (l layer) chain(path string, graph map[string]pkg) []string {
	chain := []string{l.name, path}
	seen := map[string]bool{}
	for {
		p := graph[path]
		if !p.local() || p.layer().name != "" || seen[path] {
			break
		}
		seen[path] = true
		next := ""
		for _, dep := range p.Imports {
			if !l.allows(dep, graph[dep]) {
				next = dep
				break
			}
		}
		if next == "" {
			break
		}
		chain = append(chain, next)
		path = next
	}
	return chain
}

// Scan checks the production sources selected by the Go toolchain. Never
// return a clean result when the underlying package graph cannot be loaded.
func Scan(dir string) ([]Diagnostic, error) {
	return ScanWithLoader(dir, new(source.Loader))
}

// ScanWithLoader shares successful type-checked packages with the caller's pre-write pass.
func ScanWithLoader(dir string, loader *source.Loader) ([]Diagnostic, error) {
	src := declarations.SourceReader{Loader: loader}
	root, err := filepath.Abs(dir)
	if err != nil {
		return nil, err
	}
	cmd := exec.CommandContext(loader.Context(), "go", "list", "-deps", "-json=Dir,ImportPath,Name,Imports,GoFiles,CgoFiles,Module", "./...")
	cmd.Dir = root
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	data, err := cmd.Output()
	if err != nil {
		return nil, fmt.Errorf("load package graph: %w: %s; check go.mod and run go mod tidy", err, strings.TrimSpace(stderr.String()))
	}
	graph := map[string]pkg{}
	dec := json.NewDecoder(bytes.NewReader(data))
	for dec.More() {
		var p pkg
		if err := dec.Decode(&p); err != nil {
			return nil, err
		}
		graph[p.ImportPath] = p
	}
	if len(graph) == 0 {
		return nil, fmt.Errorf("no Go packages loaded; check go.mod and run go mod tidy")
	}
	result := []Diagnostic{}
	readModules := sync.OnceValues(func() (map[string]declarations.Module, error) {
		modules, err := src.Read(root)
		if err != nil {
			return nil, err
		}
		rules := make(map[string]declarations.Module, len(modules))
		for _, module := range modules {
			rules[module.Path] = module
		}
		return rules, nil
	})
	for _, path := range slices.Sorted(maps.Keys(graph)) {
		p := graph[path]
		l := p.layer()
		if l.name == "" {
			continue
		}
		for _, file := range slices.Concat(p.GoFiles, p.CgoFiles) {
			filename := filepath.Join(p.Dir, file)
			rel, err := filepath.Rel(root, filename)
			if err != nil {
				return nil, err
			}
			fset := token.NewFileSet()
			f, err := parser.ParseFile(fset, filename, nil, parser.ImportsOnly)
			if err != nil {
				return nil, err
			}
			for _, imp := range f.Imports {
				path, err := strconv.Unquote(imp.Path.Value)
				if err != nil {
					return nil, err
				}
				if l.allows(path, graph[path]) {
					continue
				}
				target := graph[path]
				if destination := target.layer(); l.name == "app" && l.feature != destination.feature && strings.HasPrefix(destination.name, "ports/") {
					modules, err := readModules()
					if err != nil {
						return nil, err
					}
					exports := permittedExports(modules, p.Module.Path, l, destination, path)
					if exports != nil {
						diagnostics, err := checkExportReferences(filename, filepath.ToSlash(rel), target, exports)
						if err != nil {
							return nil, err
						}
						result = append(result, diagnostics...)
						continue
					}
				}
				pos := fset.PositionFor(imp.Pos(), false)
				result = append(result, Diagnostic{"GRT101", filepath.ToSlash(rel), pos.Line, pos.Column, l.chain(path, graph), fixes[l.name]})
			}
		}
	}
	if len(result) != 0 {
		return result, nil
	}
	purity, err := domainPurity(root, graph, loader)
	if err != nil || len(purity) > 0 {
		return purity, err
	}
	duplicates, err := registrations(root, graph, src)
	if err != nil {
		return nil, err
	}
	faults, err := validateFaults(root, graph, loader)
	return append(append(result, duplicates...), faults...), err
}
