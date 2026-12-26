package contracts

import (
	"bytes"
	"context"
	"errors"
	"go/ast"
	"go/constant"
	"go/token"
	"go/types"
	"os"
	"slices"
	"strconv"

	"github.com/techsavvyash/groot/backends/go/declarations"
	"github.com/techsavvyash/groot/runtimes/go/config"
	"golang.org/x/tools/go/packages"
)

type sourcePatch struct {
	file        string
	start, end  int
	replacement string
}

func (r *analyzer) nativeAddress(pkg *packages.Package, expr ast.Expr) (string, error) {
	if expr == nil {
		return "", errors.New("native registration requires a static address")
	}
	text, symbolic, err := r.address(pkg, expr)
	if err != nil {
		return "", err
	}
	if symbolic {
		file := pkg.Fset.File(expr.Pos())
		r.patches[expr] = sourcePatch{file: file.Name(), start: file.Offset(expr.Pos()), end: file.Offset(expr.End()), replacement: strconv.Quote(text)}
	}
	return text, nil
}

func (r *analyzer) address(pkg *packages.Package, expr ast.Expr) (string, bool, error) {
	expr = ast.Unparen(expr)
	if value := pkg.TypesInfo.Types[expr].Value; value != nil && value.Kind() == constant.String {
		return constant.StringVal(value), false, nil
	}
	if add, ok := expr.(*ast.BinaryExpr); ok && add.Op == token.ADD && types.Identical(pkg.TypesInfo.TypeOf(add), types.Typ[types.String]) {
		left, dynamicLeft, err := r.address(pkg, add.X)
		if err != nil {
			return "", false, err
		}
		right, dynamicRight, err := r.address(pkg, add.Y)
		if err != nil {
			return "", false, err
		}
		return left + right, dynamicLeft || dynamicRight, nil
	}
	if call, ok := expr.(*ast.CallExpr); ok && len(call.Args) == 1 {
		if selectKey, ok := ast.Unparen(call.Fun).(*ast.SelectorExpr); ok {
			if method := pkg.TypesInfo.Selections[selectKey]; method != nil && method.Obj().Name() == "Get" &&
				method.Obj().Pkg() != nil && method.Obj().Pkg().Path() == runtimePath+"/config" {
				if snapshot := keyObject(pkg, call.Args[0]); !r.snapshots[snapshot] {
					return "", false, r.fail(pkg, call, "registration must read a configuration snapshot parameter")
				}
				object := keyObject(pkg, selectKey.X)
				if object != nil && object.Pkg() != nil && object.Parent() == object.Pkg().Scope() {
					text, err := r.configAddress(pkg, call, declarations.ConfigBinding{Package: object.Pkg().Path(), Name: object.Name()})
					return text, true, err
				}
			}
		}
	}
	return "", false, r.fail(pkg, expr, "registration address requires literals or declared non-sensitive startup keys")
}

func keyObject(pkg *packages.Package, expr ast.Expr) *types.Var {
	switch ref := ast.Unparen(expr).(type) {
	case *ast.Ident:
		symbol, _ := pkg.TypesInfo.Uses[ref].(*types.Var)
		return symbol
	case *ast.SelectorExpr:
		symbol, _ := pkg.TypesInfo.Uses[ref.Sel].(*types.Var)
		return symbol
	default:
		return nil
	}
}

func (r *analyzer) configAddress(pkg *packages.Package, at ast.Node, binding declarations.ConfigBinding) (string, error) {
	configuration, err := r.bindings()
	if err != nil {
		return "", err
	}
	key := configuration.bindings[binding]
	if text, ok := r.effective[key]; ok {
		return text, nil
	}
	for _, def := range configuration.definitions {
		if def.Key != key || def.Sensitive || def.Lifecycle != "startup" || def.Type != "string" {
			continue
		}
		var text string
		if r.environment == "" {
			if def.Default == nil {
				return "", r.fail(pkg, at, "required registration key has no default; select a deployment with --env")
			}
			text, _ = def.Default.(string)
		} else {
			// Conditional requiredness can depend on deployment credentials.
			// Address export always needs the public value and never resolves
			// other definitions to decide if this key should be present.
			if def.When != nil {
				def.Required, def.When = true, nil
			}
			store, err := config.Load(context.Background(), []config.Definition{def}, config.Options{
				Dir: r.settingsDirectory, Env: r.environment, LookupEnv: os.LookupEnv,
			})
			if err != nil {
				return "", r.fail(pkg, at, "cannot load public registration key for the selected environment")
			}
			value, _ := store.Snapshot().Explain(key)
			resolved, ok := value.Value.(string)
			if !value.Present || !ok {
				return "", r.fail(pkg, at, "public registration key is unavailable for the selected environment")
			}
			text = resolved
		}
		r.effective[key] = text
		return text, nil
	}
	return "", r.fail(pkg, at, "registration requires a declared non-sensitive startup string key")
}

func applyAddressPatches(sources map[string][]byte, changes map[ast.Node]sourcePatch) error {
	files := make(map[string][]sourcePatch)
	for _, patch := range changes {
		files[patch.file] = append(files[patch.file], patch)
	}
	for file, patches := range files {
		data, ok := sources[file]
		if !ok {
			return errors.New("registration source is unavailable for contract export")
		}
		slices.SortFunc(patches, func(a, b sourcePatch) int { return a.start - b.start })
		var rewritten bytes.Buffer
		offset := 0
		for _, patch := range patches {
			if patch.start < offset || patch.end < patch.start || patch.end > len(data) {
				return errors.New("invalid registration source overlay")
			}
			rewritten.Write(data[offset:patch.start])
			rewritten.WriteString(patch.replacement)
			offset = patch.end
		}
		rewritten.Write(data[offset:])
		sources[file] = rewritten.Bytes()
	}
	return nil
}
