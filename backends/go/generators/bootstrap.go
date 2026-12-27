package scaffold

import (
	"errors"
	"fmt"
	"go/ast"
	"path/filepath"
	"strings"

	"github.com/techsavvyash/groot/backends/go/declarations"
	"github.com/techsavvyash/groot/internal/filetree"
)

const bootstrapDir = "internal/bootstrap"

func newBootstrap(dir, name string) error {
	app := fmt.Sprintf(`package bootstrap
import groot %q

// Application declares every module and the hosts available to this service.
var Application = groot.Application{
 Name:%q,
 Modules:groot.Modules(),
 Transports:Transports,
}
`, runtimeModule, name)
	transports := fmt.Sprintf(`package bootstrap
import (
 groot %q
 httpx %q
 mcpx %q
)

// Transports declares which native hosts the application supports.
var Transports = groot.Transports(httpx.Transport(), mcpx.Transport())
`, runtimeModule, runtimeModule+"/httpx", runtimeModule+"/mcpx")
	if err := write(filepath.Join(dir, bootstrapDir, "application.go"), app); err != nil {
		return err
	}
	return write(filepath.Join(dir, bootstrapDir, "transports.go"), transports)
}

func (g generation) applicationModuleChange(feature string) ([]filetree.Change, error) {
	file := filepath.Join(bootstrapDir, "application.go")
	image, err := filetree.Read(g.root, file)
	if err != nil {
		return nil, err
	}
	if !image.Exists() {
		if _, err := declarations.ReadApplication(g.dir); err != nil {
			return nil, err
		}
		return nil, nil
	}
	path := strings.TrimSuffix(g.featurePath(feature), "/")
	data, aliases, err := ensureImports(image.Data, map[string]string{path: "module" + title(feature)})
	if err != nil {
		return nil, err
	}
	set, parsed, err := parseSource(data)
	if err != nil {
		return nil, err
	}
	app := namedLiteral(parsed, "Application")
	if app == nil {
		return nil, errors.New("bootstrap.Application must remain a static groot.Application declaration")
	}
	for _, field := range app.Elts {
		named, ok := field.(*ast.KeyValueExpr)
		if !ok {
			continue
		}
		key, ok := named.Key.(*ast.Ident)
		if !ok || key.Name != "Modules" {
			continue
		}
		value := ast.Unparen(named.Value)
		if ref, ok := value.(*ast.Ident); ok {
			if spec, ok := namedValue(parsed, ref.Name); ok {
				value = ast.Unparen(spec)
			}
		}
		call, ok := value.(*ast.CallExpr)
		if !ok || !selectorOf(call.Fun, aliases[runtimeModule], "Modules") {
			return nil, errors.New("bootstrap.Application.Modules must remain a static groot.Modules call")
		}
		entry := aliases[path] + ".Module"
		for _, arg := range call.Args {
			if selectorOf(arg, aliases[path], "Module") {
				return nil, fmt.Errorf("bootstrap.Application already declares module %s", feature)
			}
		}
		data = appendCallArg(data, set, call, entry)
		return []filetree.Change{{Path: file, Old: image, New: filetree.ExistingFile(data, image.Mode)}}, nil
	}
	return nil, errors.New("bootstrap.Application has no Modules field")
}

func (g generation) transportChanges(feature, kind, adapterPath, register string, changes []filetree.Change) ([]filetree.Change, error) {
	app, err := declarations.ReadApplication(g.dir)
	if err != nil {
		return nil, err
	}
	if !app.Explicit {
		return changes, nil
	}
	declared := false
	for _, host := range app.Hosts {
		declared = declared || host == kind
	}
	if !declared {
		return nil, fmt.Errorf("declare the %s host in internal/bootstrap/transports.go before generating %s", kind, register)
	}
	modulePath := filepath.Join(featureDir(feature), "module.go")
	image, err := filetree.Read(g.root, modulePath)
	if err != nil {
		return nil, err
	}
	if !image.Exists() {
		return nil, fmt.Errorf("generate module %s first", feature)
	}
	data, aliases, err := ensureImports(image.Data, map[string]string{adapterPath: "native" + strings.ToUpper(kind)})
	if err != nil {
		return nil, err
	}
	set, file, err := parseSource(data)
	if err != nil {
		return nil, err
	}
	module := namedLiteral(file, "Module")
	if module == nil {
		return nil, errors.New("Module must remain a static groot.Module declaration")
	}
	host := strings.ToUpper(kind)
	entry := aliases[adapterPath] + "." + register
	for _, item := range module.Elts {
		field, ok := item.(*ast.KeyValueExpr)
		if !ok {
			continue
		}
		id, ok := field.Key.(*ast.Ident)
		if !ok || id.Name != host {
			continue
		}
		value := ast.Unparen(field.Value)
		if ref, ok := value.(*ast.Ident); ok {
			if spec, ok := namedValue(file, ref.Name); ok {
				value = ast.Unparen(spec)
			}
		}
		call, ok := value.(*ast.CallExpr)
		if !ok || !selectorOf(call.Fun, aliases[runtimeModule], host) {
			return nil, fmt.Errorf("add %s to the module's handwritten %s declarations", register, host)
		}
		for _, arg := range call.Args {
			if selectorOf(arg, aliases[adapterPath], register) {
				return nil, fmt.Errorf("module already declares registration %s", register)
			}
		}
		data = appendCallArg(data, set, call, entry)
		return append(changes, filetree.Change{Path: modulePath, Old: image, New: filetree.ExistingFile(data, image.Mode)}), nil
	}
	data = appendElements(data, set, module.Rbrace, module.Elts, fmt.Sprintf("%s: %s.%s(%s)", host, aliases[runtimeModule], host, entry))
	return append(changes, filetree.Change{Path: modulePath, Old: image, New: filetree.ExistingFile(data, image.Mode)}), nil
}

func namedLiteral(file *ast.File, name string) *ast.CompositeLit {
	value, exists := namedValue(file, name)
	if !exists {
		return nil
	}
	literal, _ := ast.Unparen(value).(*ast.CompositeLit)
	return literal
}

func namedValue(file *ast.File, name string) (ast.Expr, bool) {
	for _, decl := range file.Decls {
		gen, ok := decl.(*ast.GenDecl)
		if !ok {
			continue
		}
		for _, spec := range gen.Specs {
			value, ok := spec.(*ast.ValueSpec)
			if ok && len(value.Names) == 1 && value.Names[0].Name == name && len(value.Values) == 1 {
				return value.Values[0], true
			}
		}
	}
	return nil, false
}
