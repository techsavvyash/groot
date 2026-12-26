package scaffold

import (
	"bytes"
	"errors"
	"fmt"
	"go/ast"
	"go/parser"
	"go/scanner"
	"go/token"
	"maps"
	"path"
	"path/filepath"
	"slices"
	"strconv"
	"strings"

	"github.com/techsavvyash/groot/internal/filetree"
)

type providerBinding struct {
	constructorPath, constructorAlias, constructor string
	portPath, portAlias, port                      string
}

func (g generation) planBinding(feature string, provider providerBinding) ([]filetree.Change, error) {
	dir := featureDir(feature)
	modulePath, servicesPath := filepath.Join(dir, "module.go"), filepath.Join(dir, "services.go")
	module, err := filetree.Read(g.root, modulePath)
	if err != nil {
		return nil, err
	}
	services, err := filetree.Read(g.root, servicesPath)
	if err != nil {
		return nil, err
	}
	if !module.Exists() {
		layout, err := g.layout(nil, false)
		if err != nil {
			return nil, err
		}
		created, err := g.createModule(feature, layout)
		if err != nil {
			return nil, err
		}
		for index := range created {
			if updated, found, err := appendProvider(created[index].New.Data, provider); err != nil {
				return nil, err
			} else if found {
				created[index].New.Data = updated
				return created, nil
			}
		}
		return nil, errors.New("generated module has no Services declaration")
	}
	for _, candidate := range []filetree.Change{{Path: servicesPath, Old: services}, {Path: modulePath, Old: module}} {
		if !candidate.Old.Exists() {
			continue
		}
		data, found, err := appendProvider(candidate.Old.Data, provider)
		if err != nil {
			return nil, fmt.Errorf("%s: %w", candidate.Path, err)
		}
		if found {
			candidate.New = filetree.ExistingFile(data, candidate.Old.Mode)
			return []filetree.Change{candidate}, nil
		}
	}
	return nil, errors.New("expected a static groot.Services(...) declaration in the module; add the provider manually")
}

func parseSource(src []byte) (*token.FileSet, *ast.File, error) {
	set := token.NewFileSet()
	file, err := parser.ParseFile(set, "", src, parser.ParseComments)
	return set, file, err
}

func servicesCall(file *ast.File, groot string) *ast.CallExpr {
	recognize := func(value ast.Expr) *ast.CallExpr {
		call, ok := ast.Unparen(value).(*ast.CallExpr)
		if !ok || call.Ellipsis.IsValid() {
			return nil
		}
		sel, ok := call.Fun.(*ast.SelectorExpr)
		if !ok || sel.Sel.Name != "Services" {
			return nil
		}
		id, ok := sel.X.(*ast.Ident)
		if !ok || id.Name != groot {
			return nil
		}
		return call
	}
	for _, decl := range file.Decls {
		gen, ok := decl.(*ast.GenDecl)
		if !ok || gen.Tok != token.VAR {
			continue
		}
		for _, spec := range gen.Specs {
			value := spec.(*ast.ValueSpec)
			if len(value.Names) != 1 || len(value.Values) != 1 {
				continue
			}
			switch value.Names[0].Name {
			case "Services":
				return recognize(value.Values[0])
			case "Module":
				literal, ok := ast.Unparen(value.Values[0]).(*ast.CompositeLit)
				if !ok {
					continue
				}
				for _, item := range literal.Elts {
					if field, ok := item.(*ast.KeyValueExpr); ok {
						if id, ok := field.Key.(*ast.Ident); ok && id.Name == "Services" {
							if call := recognize(field.Value); call != nil {
								return call
							}
						}
					}
				}
			}
		}
	}
	return nil
}

func importName(spec *ast.ImportSpec, pkg string) string {
	if spec.Name != nil {
		return spec.Name.Name
	}
	if pkg == runtimeModule {
		return "groot"
	}
	return path.Base(pkg)
}

func declaredImports(file *ast.File) map[string]string {
	aliases := make(map[string]string, len(file.Imports))
	for _, spec := range file.Imports {
		if name, err := strconv.Unquote(spec.Path.Value); err == nil {
			aliases[name] = importName(spec, name)
		}
	}
	return aliases
}

func ensureImports(src []byte, desired map[string]string) ([]byte, map[string]string, error) {
	set, file, err := parseSource(src)
	if err != nil {
		return nil, nil, err
	}
	aliases := declaredImports(file)
	used := map[string]bool{}
	for _, alias := range aliases {
		used[alias] = true
	}
	var additions strings.Builder
	for _, pkg := range slices.Sorted(maps.Keys(desired)) {
		if alias := aliases[pkg]; alias != "" {
			if !token.IsIdentifier(alias) || alias == "_" {
				return nil, nil, fmt.Errorf("unsupported import alias for %s", pkg)
			}
			continue
		}
		base := desired[pkg]
		alias := base
		for suffix := 2; used[alias] || file.Scope.Lookup(alias) != nil; suffix++ {
			alias = base + strconv.Itoa(suffix)
		}
		used[alias] = true
		aliases[pkg] = alias
		fmt.Fprintf(&additions, "import %s %q\n", alias, pkg)
	}
	if additions.Len() == 0 {
		return src, aliases, nil
	}
	position := set.Position(file.Name.End()).Offset
	for _, decl := range file.Decls {
		if gen, ok := decl.(*ast.GenDecl); ok && gen.Tok == token.IMPORT {
			position = set.Position(decl.End()).Offset
		}
	}
	// Keep comments on the original import and avoid reformatting handwritten code.
	for position < len(src) && src[position] != '\n' {
		position++
	}
	if position < len(src) {
		position++
	}
	newSrc := string(src[:position]) + "\n" + additions.String() + string(src[position:])
	return []byte(newSrc), aliases, nil
}

func appendProvider(src []byte, provider providerBinding) ([]byte, bool, error) {
	_, file, err := parseSource(src)
	if err != nil {
		return nil, false, err
	}
	if servicesCall(file, declaredImports(file)[runtimeModule]) == nil {
		return nil, false, nil
	}
	src, aliases, err := ensureImports(src, map[string]string{
		runtimeModule: "groot", provider.constructorPath: provider.constructorAlias, provider.portPath: provider.portAlias,
	})
	if err != nil {
		return nil, false, err
	}
	fset, file, err := parseSource(src)
	if err != nil {
		return nil, false, err
	}
	g := aliases[runtimeModule]
	call := servicesCall(file, g)
	entry := fmt.Sprintf("%s.Provide(%s.%s).As(%s.Port[%s.%s]())", g, aliases[provider.constructorPath],
		provider.constructor, g, aliases[provider.portPath], provider.port)
	return appendCallArg(src, fset, call, entry), true, nil
}

func appendCallArg(src []byte, fset *token.FileSet, call *ast.CallExpr, entry string) []byte {
	return appendElements(src, fset, call.Rparen, call.Args, entry)
}

func appendElements(src []byte, fset *token.FileSet, closing token.Pos, args []ast.Expr, entry string) []byte {
	pos := fset.Position(closing).Offset
	lineStart := bytes.LastIndexByte(src[:pos], '\n') + 1
	indent := ""
	if len(bytes.TrimSpace(src[lineStart:pos])) == 0 {
		indent = string(src[lineStart:pos])
		pos = lineStart
	}
	prefix := string(src[:pos])
	if n := len(args); n > 0 {
		last := fset.Position(args[n-1].End()).Offset
		var scan scanner.Scanner
		trailing := src[last:pos]
		scan.Init(token.NewFileSet().AddFile("", -1, len(trailing)), trailing, nil, 0)
		if _, next, _ := scan.Scan(); next != token.COMMA {
			prefix = prefix[:last] + "," + prefix[last:]
		}
	}
	if !strings.HasSuffix(prefix, "\n") {
		prefix += "\n"
	}
	return []byte(prefix + indent + "\t" + entry + ",\n" + string(src[pos:]))
}
