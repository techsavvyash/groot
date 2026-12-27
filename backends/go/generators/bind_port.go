package scaffold

import (
	"errors"
	"fmt"
	"go/ast"
	"go/types"
	"maps"
	"path/filepath"
	"slices"
	"strings"

	"github.com/techsavvyash/groot/backends/go/declarations"
	gosource "github.com/techsavvyash/groot/backends/go/source"
	"github.com/techsavvyash/groot/internal/filetree"
)

func (g generation) planBoundPort(feature, name, implementation string) ([]filetree.Change, error) {
	symbol, err := selectedPort(implementation)
	if err != nil {
		return nil, err
	}
	modules, err := declarations.Read(g.dir)
	if err != nil {
		return nil, err
	}
	var providers []declarations.Provider
	for _, module := range modules {
		if module.Name != feature {
			continue
		}
		for _, provider := range module.Providers {
			if symbol == provider.Concrete || symbol == provider.Constructor || "New"+symbol == provider.Constructor {
				providers = append(providers, provider)
			}
		}
	}
	if len(providers) > 1 {
		return nil, fmt.Errorf("more than one provider matches %s", implementation)
	}
	provider := declarations.Provider{Constructor: "New" + symbol, Concrete: symbol, Package: g.featurePath(feature) + "app"}
	if len(providers) == 1 {
		provider = providers[0]
	}
	portPath := g.featurePath(feature) + "ports/inbound"
	var primary string
	patterns := []string{provider.Package}
	for _, port := range provider.Ports {
		if port.Package == portPath && port.Name == provider.Concrete {
			primary = port.Name
			patterns = append(patterns, portPath)
			break
		}
	}
	pkgs, err := gosource.Load(g.dir, patterns...)
	if err != nil {
		return nil, err
	}
	pkg := pkgs[0]
	var primaryType types.Type
	for _, loaded := range pkgs {
		if loaded.PkgPath == provider.Package {
			pkg = loaded
		}
		if primary != "" && loaded.PkgPath == portPath {
			if err := gosource.Ready(loaded); err != nil {
				return nil, err
			}
			if object := loaded.Types.Scope().Lookup(primary); object != nil {
				primaryType = object.Type()
			}
		}
	}
	if len(pkg.Errors) != 0 {
		return nil, fmt.Errorf("load implementation %s: %s", implementation, pkg.Errors[0])
	}
	if err := gosource.Ready(pkg); err != nil {
		return nil, err
	}
	constructor, ok := pkg.Types.Scope().Lookup(provider.Constructor).(*types.Func)
	if !ok || constructor.Signature().Results().Len() == 0 {
		return nil, fmt.Errorf("%s must name an existing provider or exported application constructor", implementation)
	}
	concrete, ok := constructor.Signature().Results().At(0).Type().(*types.Pointer)
	if !ok {
		return nil, errors.New("application constructor must return a pointer to the implementation")
	}
	methods := types.NewMethodSet(concrete)
	portDir := filepath.Join(featureDir(feature), "ports", "inbound")
	portPkg, err := g.packageName(portDir, "inbound")
	if err != nil {
		return nil, err
	}
	portName := title(name)
	if err := g.noType(portDir, portName); err != nil {
		return nil, err
	}
	rendered, imports, err := portMethodDeclarations(methods, g.featurePath(feature)+"ports/inbound")
	if err != nil {
		return nil, err
	}
	var definition strings.Builder
	if primaryType != nil && equivalentPortMethods(types.NewMethodSet(primaryType), methods) {
		fmt.Fprintf(&definition, "package %s\n\ntype %s interface { %s }\n", portPkg, portName, primary)
	} else {
		fmt.Fprintf(&definition, "package %s\n\nimport(\n", portPkg)
		for _, path := range slices.Sorted(maps.Keys(imports)) {
			fmt.Fprintf(&definition, "%s %q\n", imports[path], path)
		}
		fmt.Fprintf(&definition, ")\n\ntype %s interface{\n%s}\n", portName, rendered)
	}
	changes, err := g.createFiles(portDir, []source{{name + ".go", definition.String()}})
	if err != nil {
		return nil, err
	}
	if len(providers) == 0 {
		binding := providerBinding{
			constructorPath: provider.Package, constructorAlias: "app", constructor: provider.Constructor,
			portPath: g.featurePath(feature) + "ports/inbound", portAlias: "inbound", port: portName,
		}
		decl, err := g.planBinding(feature, binding)
		if err != nil {
			return nil, err
		}
		return append(changes, decl...), nil
	}
	change, err := g.extendBinding(feature, provider, portName)
	if err != nil {
		return nil, err
	}
	return append(changes, change), nil
}

func equivalentPortMethods(contract, methods *types.MethodSet) bool {
	count := 0
	for i := range methods.Len() {
		method := methods.At(i).Obj()
		if !method.Exported() {
			continue
		}
		count++
		other := contract.Lookup(method.Pkg(), method.Name())
		if other == nil || !types.Identical(other.Obj().Type(), method.Type()) {
			return false
		}
	}
	return contract.Len() == count
}

func portMethodDeclarations(methods *types.MethodSet, portPath string) (string, map[string]string, error) {
	imports := map[string]string{}
	used := map[string]bool{}
	circular := false
	qualify := func(pkg *types.Package) string {
		if pkg.Path() == portPath {
			return ""
		}
		if alias := imports[pkg.Path()]; alias != "" {
			return alias
		}
		base := pkg.Name()
		alias := base
		for index := 2; used[alias]; index++ {
			alias = fmt.Sprintf("%s%d", base, index)
		}
		used[alias] = true
		imports[pkg.Path()] = alias
		if strings.Contains(pkg.Path(), "/app") || strings.Contains(pkg.Path(), "/adapters/") {
			circular = true
		}
		return alias
	}
	var rendered strings.Builder
	for index := 0; index < methods.Len(); index++ {
		method := methods.At(index).Obj()
		if method.Exported() {
			fmt.Fprintf(&rendered, "%s%s\n", method.Name(), strings.TrimPrefix(types.TypeString(method.Type(), qualify), "func"))
		}
	}
	if circular {
		return "", nil, errors.New("implementation exposes application or adapter types; move the port's value types to the domain")
	}
	if rendered.Len() == 0 {
		return "", nil, errors.New("implementation has no exported methods")
	}
	return rendered.String(), imports, nil
}

func (g generation) extendBinding(feature string, provider declarations.Provider, port string) (filetree.Change, error) {
	origin, err := filetree.Read(g.root, provider.File)
	if err != nil {
		return filetree.Change{}, err
	}
	path := g.featurePath(feature) + "ports/inbound"
	data, aliases, err := ensureImports(origin.Data, map[string]string{runtimeModule: "groot", path: "inbound"})
	if err != nil {
		return filetree.Change{}, err
	}
	set, file, err := parseSource(data)
	if err != nil {
		return filetree.Change{}, err
	}
	var binding *ast.CallExpr
	ast.Inspect(file, func(node ast.Node) bool {
		call, ok := node.(*ast.CallExpr)
		if !ok {
			return true
		}
		selection, ok := call.Fun.(*ast.SelectorExpr)
		if !ok || selection.Sel.Name != "As" {
			return true
		}
		provide, ok := selection.X.(*ast.CallExpr)
		if !ok || len(provide.Args) != 1 || !selectorOf(provide.Fun, aliases[runtimeModule], "Provide") {
			return true
		}
		if selectorOf(provide.Args[0], aliases[provider.Package], provider.Constructor) {
			binding = call
			return false
		}
		if ident, ok := provide.Args[0].(*ast.Ident); ok && provider.Package == strings.TrimSuffix(g.featurePath(feature), "/") && ident.Name == provider.Constructor {
			binding = call
			return false
		}
		return true
	})
	if binding == nil {
		return filetree.Change{}, fmt.Errorf("%s: add the inbound port to the static binding for %s", provider.File, provider.Constructor)
	}
	entry := fmt.Sprintf("%s.Port[%s.%s]()", aliases[runtimeModule], aliases[path], port)
	return filetree.Change{Path: provider.File, Old: origin, New: filetree.ExistingFile(appendCallArg(data, set, binding, entry), origin.Mode)}, nil
}
