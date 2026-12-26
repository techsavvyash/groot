package declarations

import (
	"fmt"
	"go/ast"
	"go/constant"
	"go/parser"
	"go/token"
	"go/types"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/techsavvyash/groot/runtimes/go/config"
	"golang.org/x/tools/go/packages"
	"golang.org/x/tools/go/types/typeutil"
)

const configPackage = runtimePath + "/config"

// ReadConfig reads reserved Config declarations in internal/<feature>/config.go.
// Type checking resolves imported aliases and constants, without executing any
// package initializers.
func ReadConfig(dir string) ([]config.Definition, error) {
	root, err := filepath.Abs(dir)
	if err != nil {
		return nil, err
	}
	patterns, err := configPatterns(root)
	if err != nil || len(patterns) == 0 {
		return []config.Definition{}, err
	}
	pkgs, err := packages.Load(&packages.Config{Dir: root, Mode: packages.LoadSyntax}, patterns...)
	if err != nil {
		return nil, fmt.Errorf("load Go configuration packages")
	}
	slices.SortFunc(pkgs, func(left, right *packages.Package) int { return strings.Compare(left.PkgPath, right.PkgPath) })
	var results []config.Definition
	for _, pkg := range pkgs {
		if len(pkg.Errors) != 0 {
			return nil, fmt.Errorf("%s: Go configuration package does not type-check", pkg.Errors[0].Pos)
		}
		obj := pkg.Types.Scope().Lookup("Config")
		if obj == nil || filepath.Base(pkg.Fset.PositionFor(obj.Pos(), false).Filename) != "config.go" {
			continue
		}
		base := reader{Package: pkg, root: root, values: make(map[types.Object]ast.Expr)}
		for _, initializer := range pkg.TypesInfo.InitOrder {
			if len(initializer.Lhs) == 1 {
				base.values[initializer.Lhs[0]] = initializer.Rhs
			}
		}
		r := configReader{
			reader:     base,
			tracked:    map[types.Object]bool{obj: true},
			keys:       make(map[*ast.CallExpr]string),
			conditions: make(map[int]*ast.CallExpr),
		}
		expr, declared := r.values[obj]
		if !declared {
			file := pkg.Fset.PositionFor(obj.Pos(), false).Filename
			return nil, fmt.Errorf("%s: Config must have a static configuration group initializer", file)
		}
		feature := filepath.Base(filepath.Dir(pkg.Fset.PositionFor(obj.Pos(), false).Filename))
		if err := r.group(expr, "", feature); err != nil {
			return nil, err
		}
		if err := r.checkAssignments(); err != nil {
			return nil, err
		}
		for index, decl := range r.locals {
			if target, pending := r.conditions[index]; pending {
				key, registered := r.keys[target]
				if !registered {
					return nil, r.fail(target, "conditional selector is absent from Config; use its fully qualified key")
				}
				decl.When.Key = key
			}
			results = append(results, decl)
		}
	}

	slices.SortFunc(results, func(left, right config.Definition) int { return strings.Compare(left.Key, right.Key) })
	if err := config.ValidateDefinitions(results); err != nil {
		return nil, err
	}
	return results, nil
}

func configPatterns(root string) ([]string, error) {
	entries, err := os.ReadDir(filepath.Join(root, "internal"))
	if os.IsNotExist(err) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var patterns []string
	for _, feature := range entries {
		if !feature.IsDir() {
			continue
		}
		relative := filepath.Join("internal", feature.Name(), "config.go")
		file, err := parser.ParseFile(token.NewFileSet(), filepath.Join(root, relative), nil, parser.SkipObjectResolution)
		if os.IsNotExist(err) {
			continue
		}
		if err != nil {
			return nil, fmt.Errorf("%s: invalid Go configuration declaration", filepath.ToSlash(relative))
		}
		for _, declaration := range file.Decls {
			group, ok := declaration.(*ast.GenDecl)
			if !ok || group.Tok != token.VAR {
				continue
			}
			for _, spec := range group.Specs {
				for _, name := range spec.(*ast.ValueSpec).Names {
					if name.Name == "Config" {
						patterns = append(patterns, "./internal/"+feature.Name())
					}
				}
			}
		}
	}
	return patterns, nil
}

type configReader struct {
	reader
	tracked    map[types.Object]bool
	keys       map[*ast.CallExpr]string
	conditions map[int]*ast.CallExpr
	locals     []config.Definition
}

func (r configReader) resolve(expr ast.Expr) ast.Expr {
	for {
		expr = ast.Unparen(expr)
		name, ok := expr.(*ast.Ident)
		if !ok {
			return expr
		}
		obj := r.TypesInfo.Uses[name]
		next := r.values[obj]
		if next == nil {
			return expr
		}
		r.tracked[obj] = true
		expr = next
	}
}

func (r configReader) staticCall(expr ast.Expr) (*ast.CallExpr, string, error) {
	if call, ok := r.resolve(expr).(*ast.CallExpr); ok && !call.Ellipsis.IsValid() {
		callee := typeutil.StaticCallee(r.TypesInfo, call)
		if callee != nil && callee.Pkg() != nil && callee.Pkg().Path() == configPackage {
			return call, callee.Name(), nil
		}
	}
	return nil, "", r.fail(expr, "expected a static Groot configuration declaration")
}

func (r *configReader) group(expr ast.Expr, prefix, feature string) error {
	call, name, err := r.staticCall(expr)
	if err != nil {
		return err
	}
	if name != "Group" {
		return r.fail(expr, "expected config.Group")
	}
	local, err := r.string(call.Args[0])
	if err != nil {
		return err
	}
	if feature != "" && local != feature {
		return r.fail(call.Args[0], "configuration group must use the feature name %q", feature)
	}
	if local == "" {
		return r.fail(call.Args[0], "configuration group requires a prefix")
	}
	prefix = configJoin(prefix, local)
	for _, child := range call.Args[1:] {
		call, constructor, err := r.staticCall(child)
		if err != nil {
			return err
		}
		if constructor == "Group" {
			if err := r.group(call, prefix, ""); err != nil {
				return err
			}
			continue
		}
		if err := r.key(call, constructor, prefix); err != nil {
			return err
		}
	}
	return nil
}

func configJoin(prefix, key string) string {
	if prefix == "" {
		return key
	}
	return prefix + "." + key
}

func (r *configReader) key(call *ast.CallExpr, constructor, prefix string) error {
	def := config.Definition{Lifecycle: "startup"}
	switch constructor {
	case "Bool", "Int", "Int64", "Duration", "String", "Enum", "Provider":
		def.Type = strings.ToLower(constructor)
	case "Secret":
		def.Type = "string"
		def.Sensitive = true
	default:
		return r.fail(call, "unsupported configuration key declaration")
	}
	name, err := r.string(call.Args[0])
	if err != nil {
		return err
	}
	if name == "" {
		return r.fail(call.Args[0], "configuration key requires a name")
	}
	def.Key = configJoin(prefix, name)
	options := call.Args[1:]
	if def.Type == "enum" || def.Type == "provider" {
		def.Values, err = r.allowedValues(options[0])
		if err != nil {
			return err
		}
		options = options[1:]
	}
	var when *ast.CallExpr
	for _, option := range options {
		if err := r.option(&def, &when, prefix, option); err != nil {
			return err
		}
	}
	if def.Sensitive && def.Default != nil {
		return r.fail(call, "sensitive keys cannot declare a default")
	}
	r.keys[call] = def.Key
	if when != nil {
		r.conditions[len(r.locals)] = when
	}
	r.locals = append(r.locals, def)
	return nil
}

func (r configReader) allowedValues(expr ast.Expr) ([]string, error) {
	value := r.resolve(expr)
	switch source := value.(type) {
	case *ast.CompositeLit:
		return r.strings(source.Elts)
	case *ast.CallExpr:
		call, name, err := r.staticCall(source)
		if err == nil && name == "Values" {
			return r.strings(call.Args)
		}
	}
	return nil, r.fail(expr, "expected config.Values or a string slice literal")
}

func (r configReader) option(def *config.Definition, when **ast.CallExpr, prefix string, expr ast.Expr) error {
	call, name, err := r.staticCall(expr)
	if err != nil {
		return err
	}
	switch name {
	case "Required":
		def.Required = true
	case "RequiredWhen":
		equals, err := r.string(call.Args[1])
		if err != nil {
			return err
		}
		def.Required = true
		def.When = &config.Condition{Equals: equals}
		*when = nil
		if value := r.constant(call.Args[0]); value != nil && value.Kind() == constant.String {
			def.When.Key = constant.StringVal(value)
		} else {
			selector, _, err := r.staticCall(call.Args[0])
			if err != nil {
				return r.fail(call.Args[0], "expected a selector declaration or its fully qualified key")
			}
			*when = selector
		}
	case "Sensitive":
		def.Sensitive = true
	case "StartupOnly":
		def.Lifecycle = "startup"
	case "Reloadable":
		def.Lifecycle = "reloadable"
	case "Default":
		def.Default, err = r.defaultValue(def.Type, call.Args[0])
	case "Min", "Max":
		var bound int64
		bound, err = r.integer(call.Args[0])
		if name == "Min" {
			def.Min = &bound
		} else {
			def.Max = &bound
		}
	case "Description":
		def.Description, err = r.string(call.Args[0])
	case "Aliases":
		var aliases []string
		aliases, err = r.strings(call.Args)
		for _, alias := range aliases {
			if !strings.HasPrefix(alias, "GROOT_") {
				alias = configJoin(prefix, alias)
			}
			def.Aliases = append(def.Aliases, alias)
		}
	default:
		return r.fail(expr, "unsupported configuration option")
	}
	return err
}

func (r configReader) constant(expr ast.Expr) constant.Value {
	return r.TypesInfo.Types[r.resolve(expr)].Value
}

func (r configReader) strings(expressions []ast.Expr) ([]string, error) {
	values := make([]string, 0, len(expressions))
	for _, expr := range expressions {
		value, err := r.string(expr)
		if err != nil {
			return nil, err
		}
		values = append(values, value)
	}
	return values, nil
}

func (r configReader) string(expr ast.Expr) (string, error) {
	if value := r.constant(expr); value != nil && value.Kind() == constant.String {
		return constant.StringVal(value), nil
	}
	return "", r.fail(expr, "expected a constant string")
}

func (r configReader) integer(expr ast.Expr) (int64, error) {
	if value := r.constant(expr); value != nil && value.Kind() == constant.Int {
		if number, ok := constant.Int64Val(value); ok {
			return number, nil
		}
	}
	return 0, r.fail(expr, "expected a constant signed 64-bit integer")
}

func (r configReader) defaultValue(kind string, expr ast.Expr) (any, error) {
	source := r.resolve(expr)
	value := r.TypesInfo.Types[source].Value
	if value != nil {
		switch value.Kind() {
		case constant.String:
			return constant.StringVal(value), nil
		case constant.Bool:
			return constant.BoolVal(value), nil
		case constant.Int:
			if n, ok := constant.Int64Val(value); ok {
				if kind == "duration" && types.TypeString(r.TypesInfo.TypeOf(source), nil) == "time.Duration" {
					return time.Duration(n).String(), nil
				}
				return n, nil
			}
		}
	}
	return nil, r.fail(expr, "configuration default must be a string, boolean or signed integer constant")
}

func (r configReader) checkAssignments() error {
	for _, file := range r.Syntax {
		var failure error
		ast.Inspect(file, func(node ast.Node) bool {
			if failure != nil {
				return false
			}
			switch reference := node.(type) {
			case *ast.AssignStmt:
				for _, target := range reference.Lhs {
					if r.configWrite(target) {
						failure = r.fail(target, "configuration declarations cannot be reassigned")
					}
				}
			case *ast.IncDecStmt:
				if r.configWrite(reference.X) {
					failure = r.fail(reference, "configuration declarations cannot be modified")
				}
			case *ast.RangeStmt:
				if reference.Tok == token.ASSIGN &&
					(r.configWrite(reference.Key) || r.configWrite(reference.Value)) {
					failure = r.fail(reference, "configuration declarations cannot be reassigned")
				}
			case *ast.UnaryExpr:
				if reference.Op == token.AND && r.configWrite(reference.X) {
					failure = r.fail(reference, "configuration declarations cannot be addressed")
				}
			}
			return failure == nil
		})
		if failure != nil {
			return failure
		}
	}
	return nil
}

func (r configReader) configWrite(expr ast.Expr) bool {
	switch reference := ast.Unparen(expr).(type) {
	case *ast.Ident:
		return r.tracked[r.TypesInfo.Uses[reference]]
	case *ast.StarExpr:
		return r.configWrite(reference.X)
	case *ast.SelectorExpr:
		return r.configWrite(reference.X)
	case *ast.IndexExpr:
		return r.configWrite(reference.X)
	default:
		return false
	}
}
