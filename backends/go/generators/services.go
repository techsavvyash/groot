package scaffold

import (
	"bytes"
	"errors"
	"fmt"
	"go/ast"
	"go/parser"
	"go/scanner"
	"go/token"
	"os"
	"path/filepath"
	"strconv"
	"strings"
)

// The developer owns both files. Extend only a recognizable Services call and
// leave all other declarations and comments intact.
func prepareServices(base, pkg, feature, key string) (func() error, error) {
	modulePath := filepath.Join(base, "module.go")
	servicesPath := filepath.Join(base, "services.go")
	src, err := os.ReadFile(servicesPath)
	if errors.Is(err, os.ErrNotExist) {
		if _, err := os.Lstat(modulePath); !os.IsNotExist(err) {
			return nil, fmt.Errorf("%s already exists without a services.go declaration", modulePath)
		}
		module := fmt.Sprintf(`package feature

import groot %q

var Module = groot.Module{Name: %q, Services: Services}
`, runtimeModule, feature)
		services := fmt.Sprintf(`package feature

import (
  groot %q
  %q
  %q
)

var Services = groot.Services(
 groot.Provide(app.New%s).As(groot.Port[inbound.%s]()),
)
`, runtimeModule, pkg+"app", pkg+"ports/inbound", key, key)
		return func() error {
			if err := write(servicesPath, services); err != nil {
				return err
			}
			return write(modulePath, module)
		}, nil
	}
	if err != nil {
		return nil, err
	}
	if _, err := os.Stat(modulePath); err != nil {
		return nil, err
	}
	updated, err := appendService(src, pkg, key)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", servicesPath, err)
	}
	return func() error {
		current, err := os.ReadFile(servicesPath)
		if err != nil {
			return err
		}
		if !bytes.Equal(src, current) {
			return fmt.Errorf("%s changed during generation", servicesPath)
		}
		return os.WriteFile(servicesPath, updated, 0644)
	}, nil
}

func appendService(src []byte, pkg, key string) ([]byte, error) {
	fset := token.NewFileSet()
	f, err := parser.ParseFile(fset, "services.go", src, parser.ParseComments)
	if err != nil {
		return nil, err
	}
	aliases := map[string]string{runtimeModule: "groot", pkg + "app": "app", pkg + "ports/inbound": "inbound"}
	for _, imp := range f.Imports {
		path, _ := strconv.Unquote(imp.Path.Value)
		if _, ok := aliases[path]; !ok {
			continue
		}
		if imp.Name != nil {
			aliases[path] = imp.Name.Name
		}
		if !token.IsIdentifier(aliases[path]) || aliases[path] == "_" {
			return nil, fmt.Errorf("unsupported import alias for %s", path)
		}
	}
	for path := range aliases {
		found := false
		for _, imp := range f.Imports {
			if p, _ := strconv.Unquote(imp.Path.Value); p == path {
				found = true
			}
		}
		if !found {
			return nil, fmt.Errorf("missing %q import, add the provider manually", path)
		}
	}
	g := aliases[runtimeModule]
	for _, decl := range f.Decls {
		d, ok := decl.(*ast.GenDecl)
		if !ok || d.Tok != token.VAR {
			continue
		}
		for _, spec := range d.Specs {
			v := spec.(*ast.ValueSpec)
			if len(v.Names) != 1 || v.Names[0].Name != "Services" || len(v.Values) != 1 {
				continue
			}
			call, ok := v.Values[0].(*ast.CallExpr)
			if !ok || call.Ellipsis.IsValid() {
				break
			}
			sel, ok := call.Fun.(*ast.SelectorExpr)
			if !ok || sel.Sel.Name != "Services" {
				break
			}
			id, ok := sel.X.(*ast.Ident)
			if !ok || id.Name != g {
				break
			}
			pos := fset.Position(call.Rparen).Offset
			lineStart := bytes.LastIndexByte(src[:pos], '\n') + 1
			indent := ""
			if len(bytes.TrimSpace(src[lineStart:pos])) == 0 {
				indent = string(src[lineStart:pos])
				pos = lineStart
			}
			prefix := string(src[:pos])
			if n := len(call.Args); n > 0 {
				last := fset.Position(call.Args[n-1].End()).Offset
				var scan scanner.Scanner
				trailing := src[last:pos]
				scan.Init(token.NewFileSet().AddFile("", -1, len(trailing)), trailing, nil, 0)
				if _, next, _ := scan.Scan(); next != token.COMMA {
					prefix = prefix[:last] + "," + prefix[last:]
				}
			}
			entry := fmt.Sprintf("%s\t%s.Provide(%s.New%s).As(%s.Port[%s.%s]()),\n", indent, g, aliases[pkg+"app"], key, g, aliases[pkg+"ports/inbound"], key)
			if !strings.HasSuffix(prefix, "\n") {
				prefix += "\n"
			}
			return []byte(prefix + entry + string(src[pos:])), nil
		}
	}
	return nil, errors.New("expected var Services = groot.Services(...), add the provider manually")
}
