package scaffold

import (
	"errors"
	"fmt"
	"go/ast"
	"path/filepath"
	"regexp"
	"strings"

	"github.com/techsavvyash/groot/internal/filetree"
)

var errorSlug = regexp.MustCompile(`^[a-z][a-z0-9]*(?:[_-][a-z][a-z0-9]*)*$`)

func (g generation) planErrors(feature string) ([]filetree.Change, error) {
	pkg, err := g.packageName(featureDir(feature), "feature")
	if err != nil {
		return nil, err
	}
	return g.createFiles(featureDir(feature), []source{{"errors.go", fmt.Sprintf("package %s\nimport fault %q\n\n// Catalog is the module's public failure contract.\nvar Catalog=fault.Catalog{}\n", pkg, runtimeModule+"/fault")}})
}

func (g generation) planError(feature, name string, args []string) ([]filetree.Change, error) {
	if len(args) != 2 || args[0] != "--kind" || (args[1] != "invalid" && args[1] != "unavailable") {
		return nil, errors.New("expected generate error FEATURE/NAME --kind invalid|unavailable")
	}
	key := strings.ReplaceAll(name, "-", "_")
	slug := strings.ReplaceAll(key, "_", "-")
	symbol := "Err" + title(slug)
	message := strings.ToUpper(name[:1]) + strings.ReplaceAll(strings.ReplaceAll(name[1:], "_", " "), "-", " ")
	base := featureDir(feature)
	ports := filepath.Join(base, "ports", "inbound")
	pkg, err := g.packageName(ports, "inbound")
	if err != nil {
		return nil, err
	}
	if err := g.noType(ports, symbol); err != nil {
		return nil, err
	}
	const sentinel = `package %s

import "errors"

// %s classifies %s failures.
var %s = errors.New(%q)
`
	changes, err := g.createFiles(ports, []source{{"error_" + key + ".go", fmt.Sprintf(sentinel, pkg, symbol, slug, symbol, message)}})
	if err != nil {
		return nil, err
	}
	catalog := filepath.Join(base, "errors.go")
	image, err := filetree.Read(g.root, catalog)
	if err != nil {
		return nil, err
	}
	change := filetree.Change{Path: catalog, Old: image, New: image}
	if !image.Exists() {
		created, err := g.planErrors(feature)
		if err != nil {
			return nil, err
		}
		change = created[0]
	}
	code := feature + "." + key
	change.New.Data, err = g.catalogEntry(change.New.Data, feature, symbol, code, title(args[1]), message)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", catalog, err)
	}
	owner, err := g.packageName(base, "feature")
	if err != nil {
		return nil, err
	}
	test, err := g.createFiles(base, []source{{"error_" + key + "_test.go", fmt.Sprintf(errorTest, owner, runtimeModule+"/fault", title(slug), code, title(args[1]), message)}})
	if err != nil {
		return nil, err
	}
	return append(append(changes, change), test...), nil
}

const errorTest = `package %s

import (
 "testing"
 fault %q
)

func Test%sCatalogEntry(t *testing.T) {
 registry,err:=fault.New(Catalog)
 if err!=nil{t.Fatal(err)}
 declaration,found:=registry.Lookup(%q)
 if !found || declaration.Kind!=fault.%s || declaration.Message!=%q {
  t.Fatalf("unexpected catalog declaration: %%+v", declaration)
 }
}
`

func (g generation) catalogEntry(data []byte, feature, symbol, code, kind, message string) ([]byte, error) {
	faultPath, portPath := runtimeModule+"/fault", g.featurePath(feature)+"ports/inbound"
	data, aliases, err := ensureImports(data, map[string]string{faultPath: "fault", portPath: "inbound"})
	if err != nil {
		return nil, err
	}
	set, file, err := parseSource(data)
	if err != nil {
		return nil, err
	}
	catalog := catalogLiteral(file, aliases[faultPath])
	if catalog == nil {
		return nil, errors.New("expected var Catalog = fault.Catalog{...}; add the sentinel to your handwritten catalog")
	}
	for _, element := range catalog.Elts {
		if call, ok := element.(*ast.CallExpr); ok && len(call.Args) > 1 {
			if literal, ok := call.Args[1].(*ast.BasicLit); ok && literal.Value == fmt.Sprintf("%q", code) {
				return nil, fmt.Errorf("catalog already declares %s", code)
			}
		}
	}
	fault := aliases[faultPath]
	entry := fmt.Sprintf("%s.Define(%s.%s,%q,%s.%s,%q)", fault, aliases[portPath], symbol, code, fault, kind, message)
	return appendElements(data, set, catalog.Rbrace, catalog.Elts, entry), nil
}

func catalogLiteral(file *ast.File, alias string) *ast.CompositeLit {
	for _, decl := range file.Decls {
		gen, ok := decl.(*ast.GenDecl)
		if !ok {
			continue
		}
		for _, spec := range gen.Specs {
			value, ok := spec.(*ast.ValueSpec)
			if !ok || len(value.Names) != 1 || value.Names[0].Name != "Catalog" || len(value.Values) != 1 {
				continue
			}
			if catalog, ok := value.Values[0].(*ast.CompositeLit); ok && selectorOf(catalog.Type, alias, "Catalog") {
				return catalog
			}
		}
	}
	return nil
}

func (g generation) catalogs(features []string, aliases map[string]string, imports *strings.Builder) (string, error) {
	var args strings.Builder
	for _, feature := range features {
		image, err := filetree.Read(g.root, filepath.Join(featureDir(feature), "errors.go"))
		if err != nil {
			return "", err
		}
		if !image.Exists() {
			continue
		}
		_, file, err := parseSource(image.Data)
		if err != nil {
			return "", err
		}
		if catalogLiteral(file, declaredImports(file)[runtimeModule+"/fault"]) != nil {
			fmt.Fprintf(&args, ",%s.Catalog", providerAlias(strings.TrimSuffix(g.featurePath(feature), "/"), aliases, imports))
		}
	}
	return args.String(), nil
}
