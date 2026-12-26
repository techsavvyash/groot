package scaffold

import (
	"bytes"
	"errors"
	"fmt"
	"go/ast"
	"go/format"
	"go/token"
	"os"
	"path/filepath"
	"slices"
	"strconv"

	"github.com/techsavvyash/groot/internal/filetree"
	"golang.org/x/tools/go/ast/astutil"
)

type moduleSource struct {
	path    string
	image   filetree.File
	set     *token.FileSet
	file    *ast.File
	service *ast.GenDecl
}

func (g generation) moduleSource(path string) (moduleSource, error) {
	image, err := filetree.Read(g.root, path)
	if err != nil || !image.Exists() {
		return moduleSource{path: path, image: image}, err
	}
	set, file, err := parseSource(image.Data)
	if err != nil {
		return moduleSource{}, fmt.Errorf("%s: %w", path, err)
	}
	result := moduleSource{path: path, image: image, set: set, file: file}
	for _, decl := range file.Decls {
		gen, ok := decl.(*ast.GenDecl)
		if !ok || gen.Tok != token.VAR {
			continue
		}
		for _, spec := range gen.Specs {
			value := spec.(*ast.ValueSpec)
			for _, name := range value.Names {
				if name.Name != "Services" {
					continue
				}
				if result.service != nil || len(gen.Specs) != 1 || len(value.Names) != 1 || gen.Lparen.IsValid() {
					return moduleSource{}, fmt.Errorf("%s: move Services into its own var declaration before refactoring", path)
				}
				result.service = gen
			}
		}
	}
	return result, nil
}

func (g generation) planRefactor(feature, layout string) ([]filetree.Change, error) {
	dir := featureDir(feature)
	module, err := g.moduleSource(filepath.Join(dir, "module.go"))
	if err != nil {
		return nil, err
	}
	if !module.image.Exists() {
		return nil, fmt.Errorf("%s is missing", module.path)
	}
	split, err := g.moduleSource(filepath.Join(dir, "services.go"))
	if err != nil {
		return nil, err
	}
	inline := inlineServices(module.file)
	if module.service != nil && split.service != nil || inline != nil && (module.service != nil || split.service != nil) {
		return nil, errors.New("module has multiple Services declarations")
	}
	if layout == "compact" && (module.service != nil || inline != nil) || layout == "split" && split.service != nil {
		return nil, nil
	}
	from, to := split, module
	if layout == "split" {
		from, to = module, split
	}
	var text, updated []byte
	var expression ast.Node
	switch {
	case from.service != nil:
		expression = from.service
		start := from.service.Pos()
		if from.service.Doc != nil {
			start = from.service.Doc.Pos()
		}
		first, last := from.set.Position(start).Offset, from.set.Position(from.service.End()).Offset
		for last < len(from.image.Data) && (from.image.Data[last] == ' ' || from.image.Data[last] == '\t') {
			last++
		}
		if last < len(from.image.Data) && from.image.Data[last] == '\n' {
			last++
		}
		text = bytes.TrimSpace(from.image.Data[first:last])
		updated = bytes.Join([][]byte{from.image.Data[:first], from.image.Data[last:]}, nil)
	case layout == "split" && inline != nil:
		expression = inline
		first, last := from.set.Position(inline.Pos()).Offset, from.set.Position(inline.End()).Offset
		text = append([]byte("var Services = "), from.image.Data[first:last]...)
		updated = bytes.Join([][]byte{from.image.Data[:first], []byte("Services"), from.image.Data[last:]}, nil)
	default:
		return nil, errors.New("module has no static Services declaration to move")
	}
	used := make(map[string]string)
	for path, alias := range declaredImports(from.file) {
		if selectorUsed(expression, alias) {
			used[path] = alias
		}
	}
	destination := to.image.Data
	if !to.image.Exists() {
		destination = []byte("package " + from.file.Name.Name + "\n")
	} else if to.file.Name.Name != from.file.Name.Name {
		return nil, fmt.Errorf("%s has a different package declaration", to.path)
	}
	destination, aliases, err := ensureImports(destination, used)
	if err != nil {
		return nil, err
	}
	for path, alias := range used {
		if aliases[path] != alias {
			return nil, fmt.Errorf("%s would require changing the %s import alias; align it before refactoring", to.path, path)
		}
	}
	destination = bytes.Join([][]byte{bytes.TrimRight(destination, "\n"), []byte("\n\n"), text, []byte("\n")}, nil)
	if _, _, err := parseSource(destination); err != nil {
		return nil, fmt.Errorf("%s: %w", to.path, err)
	}
	if !to.image.Exists() {
		destination, err = format.Source(destination)
		if err != nil {
			return nil, err
		}
	}
	origin, err := withoutUnusedImports(updated, used, from.path == module.path, from.image.Mode)
	if err != nil {
		return nil, err
	}
	mode := to.image.Mode
	if mode == 0 {
		mode = 0644
	}
	return []filetree.Change{
		{Path: from.path, Old: from.image, New: origin},
		{Path: to.path, Old: to.image, New: filetree.ExistingFile(destination, mode)},
	}, nil
}

func inlineServices(file *ast.File) ast.Expr {
	if file == nil {
		return nil
	}
	for _, decl := range file.Decls {
		gen, ok := decl.(*ast.GenDecl)
		if !ok || gen.Tok != token.VAR {
			continue
		}
		for _, spec := range gen.Specs {
			value := spec.(*ast.ValueSpec)
			if len(value.Names) != 1 || value.Names[0].Name != "Module" || len(value.Values) != 1 {
				continue
			}
			if literal, ok := value.Values[0].(*ast.CompositeLit); ok {
				for _, element := range literal.Elts {
					if field, ok := element.(*ast.KeyValueExpr); ok {
						id, _ := field.Key.(*ast.Ident)
						if id != nil && id.Name == "Services" {
							if _, inline := field.Value.(*ast.CallExpr); inline {
								return field.Value
							}
						}
					}
				}
			}
		}
	}
	return nil
}

func selectorUsed(node ast.Node, alias string) bool {
	found := false
	ast.Inspect(node, func(node ast.Node) bool {
		if selector, ok := node.(*ast.SelectorExpr); ok {
			if ident, ok := selector.X.(*ast.Ident); ok && ident.Name == alias && ident.Obj == nil {
				found = true
			}
		}
		return !found
	})
	return found
}

func withoutUnusedImports(src []byte, moved map[string]string, retain bool, mode os.FileMode) (filetree.File, error) {
	set, file, err := parseSource(src)
	if err != nil {
		return filetree.File{}, err
	}
	changed := false
	for _, spec := range slices.Clone(file.Imports) {
		path, _ := strconv.Unquote(spec.Path.Value)
		if alias := moved[path]; alias == "" || selectorUsed(file, alias) {
			continue
		}
		name := ""
		if spec.Name != nil {
			name = spec.Name.Name
		}
		changed = astutil.DeleteNamedImport(set, file, name, path) || changed
	}
	if !retain && len(file.Decls) == 0 && len(file.Comments) == 0 {
		return filetree.File{}, nil
	}
	if changed {
		var buffer bytes.Buffer
		if err := format.Node(&buffer, set, file); err != nil {
			return filetree.File{}, err
		}
		src = buffer.Bytes()
	}
	return filetree.ExistingFile(src, mode), nil
}
