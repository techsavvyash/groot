package declarations

import (
	"bytes"
	"errors"
	"fmt"
	"go/ast"
	"go/format"
	"go/token"
	"go/types"
	"os"
	"path/filepath"
	"slices"
	"strconv"

	"github.com/techsavvyash/groot/backends/go/source"
	"golang.org/x/tools/go/ast/astutil"
)

type familySite struct{ providers, selector *ast.CallExpr }

// SpecializeProviders narrows the declarations in a private build stage. Use
// the same typed family reader as inspection so aliases and split files work.
// Never run this against the developer's project.
func SpecializeProviders(dir string, pins map[string]string) error {
	if len(pins) == 0 {
		return nil
	}
	dir, err := filepath.Abs(dir)
	if err != nil {
		return err
	}
	src := SourceReader{}
	patterns, err := src.applicationConfigPatterns(dir)
	if err != nil {
		return err
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		return err
	}
	defer root.Close()
	// Use private syntax trees. Include consumers in other packages so an
	// exported provider used outside its family never gets pruned.
	pkgs, err := source.Load(dir, append(patterns, "./...")...)
	if err != nil {
		return err
	}
	uses := map[types.Object]int{}
	for _, pkg := range pkgs {
		if err := source.Ready(pkg); err != nil {
			return err
		}
		for _, obj := range pkg.TypesInfo.Uses {
			uses[obj]++
		}
	}
	removed := map[types.Object]bool{}
	type stagedModule struct {
		configReader
		changed   map[string]bool
		selectors map[*ast.CallExpr]string
	}
	var stages []stagedModule
	found := map[string]bool{}
	fixed := map[string]string{}
	for _, pkg := range pkgs {
		if !slices.ContainsFunc(pkg.GoFiles, func(file string) bool {
			rel, err := filepath.Rel(dir, filepath.Dir(file))
			return err == nil && slices.Contains(patterns, "./"+filepath.ToSlash(rel))
		}) {
			continue
		}
		r := src.packageConfigReader(pkg, dir)
		obj := pkg.Types.Scope().Lookup("Config")
		if obj == nil {
			continue
		}
		if _, err := r.readGroup(obj, filepath.Base(pkg.PkgPath)); err != nil {
			return err
		}
		changed := map[string]bool{}
		selectors := map[*ast.CallExpr]string{}
		stages = append(stages, stagedModule{r, changed, selectors})
		entry := pkg.Types.Scope().Lookup("Module")
		if entry == nil {
			continue
		}
		r.familySites = map[string]familySite{}
		module, err := r.module(entry)
		if err != nil {
			return err
		}
		for _, f := range module.Families {
			id := f.FamilyID(module.Name)
			choice, ok := pins[id]
			if !ok {
				continue
			}
			i := slices.IndexFunc(f.Candidates, func(c Candidate) bool { return c.Name == choice })
			if i < 0 {
				return fmt.Errorf("unknown candidate for %s", id)
			}
			site := r.familySites[f.Name]
			if prev, exists := fixed[f.SelectorKey]; exists && prev != choice {
				return fmt.Errorf("conflicting choices for %s", f.SelectorKey)
			}
			fixed[f.SelectorKey] = choice
			selectors[site.selector] = choice
			for j, arg := range site.providers.Args {
				if i != j {
					r.releaseProviderAliases(arg, uses, removed, changed)
				}
			}
			site.providers.Args = []ast.Expr{site.providers.Args[i]}
			changed[r.pos(site.providers).Filename] = true
			found[id] = true
		}
	}
	if len(found) != len(pins) {
		return errors.New("could not specialize all requested Go provider families")
	}
	for _, r := range stages {
		r.dropInactiveRequirements(fixed, r.changed)
		for call, choice := range r.selectors {
			if err := r.pinSelector(call, choice); err != nil {
				return err
			}
			r.changed[r.pos(call).Filename] = true
		}
		for _, file := range r.Syntax {
			name := r.pos(file).Filename
			if !r.changed[name] {
				continue
			}
			r.trimAliases(file, removed)
			r.trimImports(file)
			var buf bytes.Buffer
			if err := format.Node(&buf, r.Fset, file); err != nil {
				return err
			}
			if err := root.WriteFile(filepath.FromSlash(name), buf.Bytes(), 0644); err != nil {
				return err
			}
		}
	}
	return nil
}

// Even a never-read package variable can keep a constructor in the binary
// through init. Follow only Groot provider aliases in the removed expression.
// A reference in another family or in handwritten code keeps the alias alive.
func (r reader) releaseProviderAliases(expr ast.Expr, uses map[types.Object]int, removed map[types.Object]bool, changed map[string]bool) {
	ast.Inspect(expr, func(n ast.Node) bool {
		id, ok := n.(*ast.Ident)
		if !ok {
			return true
		}
		obj := r.TypesInfo.Uses[id]
		init := r.values[obj]
		if init == nil {
			return true
		}
		named, ok := types.Unalias(obj.Type()).(*types.Named)
		if !ok || named.Obj().Pkg() == nil || named.Obj().Pkg().Path() != runtimePath || named.Obj().Name() != "Provider" {
			return true
		}
		uses[obj]--
		if uses[obj] == 0 {
			removed[obj] = true
			changed[r.pos(init).Filename] = true
			r.releaseProviderAliases(init, uses, removed, changed)
		}
		return true
	})
}

func (r reader) trimAliases(file *ast.File, removed map[types.Object]bool) {
	file.Decls = slices.DeleteFunc(file.Decls, func(decl ast.Decl) bool {
		vars, ok := decl.(*ast.GenDecl)
		if !ok || vars.Tok != token.VAR {
			return false
		}
		vars.Specs = slices.DeleteFunc(vars.Specs, func(spec ast.Spec) bool {
			value := spec.(*ast.ValueSpec)
			if len(value.Names) != len(value.Values) {
				return false
			}
			for i := len(value.Names) - 1; i >= 0; i-- {
				if removed[r.TypesInfo.Defs[value.Names[i]]] {
					value.Names = slices.Delete(value.Names, i, i+1)
					value.Values = slices.Delete(value.Values, i, i+1)
				}
			}
			return len(value.Names) == 0
		})
		return len(vars.Specs) == 0
	})
}

// A setting may be part of the module schema instead of a candidate's own
// group. Keep the key and its type but remove any requirement that can never
// match the narrowed selector, including one declared in a different module.
func (r configReader) dropInactiveRequirements(fixed map[string]string, changed map[string]bool) {
	inactive := map[string]bool{}
	for _, field := range r.locals {
		if condition := field.When; condition != nil {
			if choice, ok := fixed[condition.Key]; ok && choice != condition.Equals {
				inactive[field.Key] = true
			}
		}
	}
	for call, key := range r.keys {
		if !inactive[key] {
			continue
		}
		call.Args = slices.DeleteFunc(call.Args, func(arg ast.Expr) bool {
			_, name, err := r.staticCall(arg)
			return err == nil && (name == "RequiredWhen" || name == "Required")
		})
		changed[r.pos(call).Filename] = true
	}
}

// Restrict the typed selector as well as the list of constructors. A fixed
// artifact needs no deployment setting and rejects an incompatible override.
func (r configReader) pinSelector(call *ast.CallExpr, choice string) error {
	fn, ok := ast.Unparen(call.Fun).(*ast.IndexExpr)
	if !ok {
		return r.fail(call, "expected config.Provider[T]")
	}
	option := ast.Expr(ast.NewIdent("Default"))
	if sel, ok := ast.Unparen(fn.X).(*ast.SelectorExpr); ok {
		option = &ast.SelectorExpr{X: sel.X, Sel: ast.NewIdent("Default")}
	}
	literal := func() ast.Expr { return &ast.BasicLit{Kind: token.STRING, Value: strconv.Quote(choice)} }
	args := []ast.Expr{call.Args[0], &ast.CompositeLit{Type: &ast.ArrayType{Elt: ast.NewIdent("string")}, Elts: []ast.Expr{literal()}}}
	for _, arg := range call.Args[2:] {
		_, optionName, err := r.staticCall(arg)
		if err != nil {
			return err
		}
		if optionName != "Default" {
			args = append(args, arg)
		}
	}
	call.Args = append(args, &ast.CallExpr{Fun: option, Args: []ast.Expr{literal()}})
	return nil
}

// Only remove imports whose last typed reference disappeared. In particular,
// never remove a side-effect import or an adapter shared with another family.
func (r reader) trimImports(file *ast.File) {
	used := map[*types.PkgName]bool{}
	ast.Inspect(file, func(n ast.Node) bool {
		if id, ok := n.(*ast.Ident); ok {
			if pkg, ok := r.TypesInfo.Uses[id].(*types.PkgName); ok {
				used[pkg] = true
			}
		}
		return true
	})
	for _, spec := range slices.Clone(file.Imports) {
		pkg := r.TypesInfo.PkgNameOf(spec)
		if pkg == nil || used[pkg] || pkg.Name() == "_" || pkg.Name() == "." {
			continue
		}
		name := ""
		if spec.Name != nil {
			name = spec.Name.Name
		}
		astutil.DeleteNamedImport(r.Fset, file, name, pkg.Imported().Path())
	}
}
