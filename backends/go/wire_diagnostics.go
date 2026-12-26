package golang

import (
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"

	check "github.com/techsavvyash/groot/backends/go/analysis"
	"golang.org/x/mod/modfile"
)

// The pinned Wire tool emits multiline graph reports. Decode only its graph
// records, keeping compiler noise and generated-source excerpts out of them.
var (
	wireHeader   = regexp.MustCompile(`^(?:wire: )?(.*\.go):([0-9]+):([0-9]+): (.*)$`)
	wirePosition = regexp.MustCompile(`\(([^()]+\.go):([0-9]+):([0-9]+)\)$`)
	wireType     = regexp.MustCompile(`^[*\[\]A-Za-z0-9_./,-]+(?:\[[*\[\]A-Za-z0-9_./, -]+\])?$`)
	wireProvider = regexp.MustCompile(`^(?:struct )?provider(?: set)? "([A-Za-z_][A-Za-z0-9_]*)" \(`)
)

func wireGraphDiagnostics(root, output string) []check.Diagnostic {
	root, _ = filepath.Abs(root)
	var result []check.Diagnostic
	lines := strings.Split(output, "\n")
	inWireBlock := false
	for i, line := range lines {
		if strings.HasPrefix(line, "x wire:") {
			inWireBlock = true
			continue
		}
		if !strings.HasPrefix(line, "wire: ") && !(inWireBlock && strings.HasPrefix(line, "    ")) {
			inWireBlock = false
			continue
		}
		header := wireHeader.FindStringSubmatch(strings.TrimSpace(line))
		if header == nil {
			continue
		}
		d := check.Diagnostic{}
		setWirePosition(&d, root, header[1:4])
		if d.File == "" {
			continue
		}
		message := header[4]
		switch {
		case strings.Contains(message, "cycle for ") && strings.HasSuffix(message, ":"):
			d.Rule = "GRT204"
			d.Remediation = "Remove a constructor dependency from the reported cycle or move the shared dependency into an independent provider."
			for _, row := range lines[i+1:] {
				row = strings.TrimSpace(row)
				label, link := strings.CutSuffix(row, " ->")
				if link {
					var constructor string
					label, constructor, _ = strings.Cut(label, " (")
					if len(d.Chain) == 0 {
						if pos := wireConstructorPosition(root, strings.TrimSuffix(constructor, ")")); pos.IsValid() {
							setWirePosition(&d, root, []string{pos.Filename, strconv.Itoa(pos.Line), strconv.Itoa(pos.Column)})
						}
					}
				}
				if !wireType.MatchString(label) {
					break
				}
				d.Chain = append(d.Chain, label)
				if !link {
					break
				}
			}
		case strings.Contains(message, "no provider found for "):
			_, missing, _ := strings.Cut(message, "no provider found for ")
			missing, _, _ = strings.Cut(missing, ", output of injector")
			if !wireType.MatchString(missing) {
				continue
			}
			d.Rule = "GRT202"
			d.Chain = []string{missing}
			d.Remediation = "Declare a constructor, port binding, or provider family for the missing type and include it in the active module."
			for _, row := range lines[i+1:] {
				required, ok := strings.CutPrefix(strings.TrimSpace(row), "needed by ")
				if !ok {
					break
				}
				requester, provenance, _ := strings.Cut(required, " in ")
				if !wireType.MatchString(requester) {
					break
				}
				if len(d.Chain) == 1 {
					if position := wirePosition.FindStringSubmatch(provenance); position != nil {
						setWirePosition(&d, root, position[1:])
					}
				}
				d.Chain = append(d.Chain, requester)
			}
			slices.Reverse(d.Chain)
		case strings.Contains(message, "multiple bindings for "):
			_, target, _ := strings.Cut(message, "multiple bindings for ")
			if !wireType.MatchString(target) {
				continue
			}
			d.Rule = "GRT203"
			d.Chain = []string{target}
			d.Remediation = "Keep one binding for the reported type or group intentional alternatives into a provider family."
			for _, row := range lines[i+1:] {
				row = strings.TrimSpace(row)
				if row == "current:" || row == "previous:" {
					continue
				}
				origin, ok := strings.CutPrefix(row, "<- ")
				if !ok {
					break
				}
				if provider := wireProvider.FindStringSubmatch(origin); provider != nil {
					d.Chain = append(d.Chain, provider[1])
				}
			}
		}
		if d.Rule != "" && len(d.Chain) != 0 {
			result = append(result, d)
		}
	}
	slices.SortFunc(result, func(a, b check.Diagnostic) int {
		return strings.Compare(a.String(), b.String())
	})
	return slices.CompactFunc(result, func(a, b check.Diagnostic) bool {
		return a.String() == b.String()
	})
}

func setWirePosition(d *check.Diagnostic, root string, position []string) {
	file := position[0]
	if filepath.IsAbs(file) {
		var err error
		absolute := file
		file, err = filepath.Rel(root, absolute)
		if err != nil || !filepath.IsLocal(file) {
			physicalRoot, rootErr := filepath.EvalSymlinks(root)
			physicalFile, fileErr := filepath.EvalSymlinks(absolute)
			if rootErr != nil || fileErr != nil {
				return
			}
			file, err = filepath.Rel(physicalRoot, physicalFile)
			if err != nil {
				return
			}
		}
	}
	if !filepath.IsLocal(file) {
		return
	}
	d.File = filepath.ToSlash(filepath.Clean(file))
	d.Line, _ = strconv.Atoi(position[1])
	d.Column, _ = strconv.Atoi(position[2])
}

// Wire reports cycles against a provider set. Prefer the first constructor's
// declaration when it belongs to the current project.
func wireConstructorPosition(root, constructor string) token.Position {
	separator := strings.LastIndexByte(constructor, '.')
	if separator < 1 {
		return token.Position{}
	}
	packagePath, name := constructor[:separator], constructor[separator+1:]
	contents, err := os.ReadFile(filepath.Join(root, "go.mod"))
	if err != nil {
		return token.Position{}
	}
	module := modfile.ModulePath(contents)
	relative := "."
	if packagePath != module {
		var within bool
		relative, within = strings.CutPrefix(packagePath, module+"/")
		if module == "" || !within || !filepath.IsLocal(relative) {
			return token.Position{}
		}
	}
	dir := filepath.Join(root, relative)
	files, err := os.ReadDir(dir)
	if err != nil {
		return token.Position{}
	}
	fset := token.NewFileSet()
	for _, entry := range files {
		if !entry.Type().IsRegular() || !strings.HasSuffix(entry.Name(), ".go") || strings.HasSuffix(entry.Name(), "_test.go") {
			continue
		}
		file, err := parser.ParseFile(fset, filepath.Join(dir, entry.Name()), nil, parser.SkipObjectResolution)
		if err != nil {
			continue
		}
		for _, decl := range file.Decls {
			if fn, ok := decl.(*ast.FuncDecl); ok && fn.Recv == nil && fn.Name.Name == name {
				return fset.PositionFor(fn.Name.Pos(), false)
			}
		}
	}
	return token.Position{}
}
