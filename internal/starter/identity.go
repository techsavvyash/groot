package starter

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"go/ast"
	"go/format"
	"go/parser"
	"go/token"
	"regexp"
	"strconv"
	"strings"

	"github.com/techsavvyash/groot/internal/planning"
	"golang.org/x/mod/modfile"
)

// Only rename imports owned by this module and the application identity.
// Ordinary domain strings, external packages, comments and wire names stay intact.
func renameGo(files map[string][]byte, sourceName string, app planning.Application) error {
	if app.Module == "github.com/techsavvyash/groot" || app.Module == "github.com/techsavvyash/groot/runtimes/go" {
		return errors.New("service module path must differ from the Groot module path")
	}
	mod, err := modfile.Parse("go.mod", files["go.mod"], nil)
	if err != nil || mod.Module == nil {
		return errors.New("invalid Go template module")
	}
	old := mod.Module.Mod.Path
	if err := mod.AddModuleStmt(app.Module); err != nil {
		return err
	}
	files["go.mod"], err = mod.Format()
	if err != nil {
		return err
	}
	names := 0
	for path, data := range files {
		if !strings.HasSuffix(path, ".go") {
			continue
		}
		set := token.NewFileSet()
		tree, err := parser.ParseFile(set, path, data, parser.ParseComments|parser.SkipObjectResolution)
		if err != nil {
			return err
		}
		changed := false
		for _, spec := range tree.Imports {
			source, err := strconv.Unquote(spec.Path.Value)
			if err != nil {
				return err
			}
			if source == old || strings.HasPrefix(source, old+"/") {
				spec.Path.Value = strconv.Quote(app.Module + strings.TrimPrefix(source, old))
				changed = true
			}
		}
		if path == "internal/bootstrap/application.go" {
			ast.Inspect(tree, func(n ast.Node) bool {
				literal, ok := n.(*ast.CompositeLit)
				if !ok {
					return true
				}
				t, ok := literal.Type.(*ast.SelectorExpr)
				if !ok || t.Sel.Name != "Application" {
					return true
				}
				for _, element := range literal.Elts {
					pair, ok := element.(*ast.KeyValueExpr)
					if !ok {
						continue
					}
					key, _ := pair.Key.(*ast.Ident)
					value, _ := pair.Value.(*ast.BasicLit)
					if key != nil && key.Name == "Name" && value != nil && value.Value == strconv.Quote(sourceName) {
						value.Value = strconv.Quote(app.Name)
						names++
						changed = true
					}
				}
				return false
			})
		}
		if changed {
			var b bytes.Buffer
			if err := format.Node(&b, set, tree); err != nil {
				return err
			}
			files[path] = b.Bytes()
		}
	}
	if names != 1 {
		return errors.New("expected one named Go application in the template")
	}
	return nil
}

func renameTypeScript(files map[string][]byte, sourceName, name string) error {
	// A template has one statically named application in its bootstrap file.
	const root = "src/bootstrap/application.ts"
	pattern := regexp.MustCompile(`(\bGroot\.application\(\s*\{\s*name:\s*)` + regexp.QuoteMeta(strconv.Quote(sourceName)))
	if len(pattern.FindAll(files[root], -1)) != 1 {
		return errors.New("expected one named TypeScript application in the template")
	}
	files[root] = pattern.ReplaceAll(files[root], []byte("$1"+strconv.Quote(name)))
	for _, path := range []string{"package.json", "package-lock.json"} {
		var pkg map[string]any
		if json.Unmarshal(files[path], &pkg) != nil || pkg["name"] != sourceName {
			return fmt.Errorf("invalid template %s", path)
		}
		pkg["name"] = name
		if path == "package-lock.json" {
			packages, _ := pkg["packages"].(map[string]any)
			top, _ := packages[""].(map[string]any)
			if top == nil {
				return errors.New("invalid TypeScript template lock")
			}
			top["name"] = name
		}
		b, err := json.MarshalIndent(pkg, "", "  ")
		if err != nil {
			return err
		}
		files[path] = append(b, '\n')
	}
	files[".npmrc"] = []byte("install-links=false\n")
	return nil
}
