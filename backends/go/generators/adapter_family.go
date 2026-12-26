package scaffold

import (
	"errors"
	"fmt"
	"go/ast"
	"path/filepath"
	"slices"
	"strconv"
	"strings"

	"github.com/techsavvyash/groot/backends/go/declarations"
	"github.com/techsavvyash/groot/internal/filetree"
)

type adapterOptions struct {
	ports               []string
	family, driver      string
	bind, defaultChoice bool
}

func parseAdapterArgs(args []string) (adapterOptions, error) {
	var opts adapterOptions
	if len(args) == 0 || args[0] != "outbound" {
		return opts, errors.New("expected generate adapter outbound FEATURE/NAME")
	}
	args = args[1:]
	for len(args) > 0 {
		flag, value, inline := strings.Cut(args[0], "=")
		args = args[1:]
		if flag == "--bind" || flag == "--default" {
			if inline {
				return opts, fmt.Errorf("%s does not take a value", flag)
			}
			if flag == "--bind" {
				opts.bind = true
			} else {
				opts.defaultChoice = true
			}
			continue
		}
		if !inline {
			if len(args) == 0 || strings.HasPrefix(args[0], "--") {
				return opts, fmt.Errorf("%s requires a value", flag)
			}
			value, args = args[0], args[1:]
		}
		switch flag {
		case "--implements":
			for entry := range strings.SplitSeq(value, ",") {
				name, err := selectedPort(entry)
				if err != nil {
					return opts, err
				}
				if slices.Contains(opts.ports, name) {
					return opts, fmt.Errorf("duplicate outbound port %s", name)
				}
				opts.ports = append(opts.ports, name)
			}
		case "--driver":
			if opts.driver != "" || value != "postgres" {
				return opts, errors.New("--driver requires postgres")
			}
			opts.driver = value
		case "--family":
			if opts.family != "" || !namePattern.MatchString(value) {
				return opts, errors.New("--family requires one lower-case kebab-case name")
			}
			opts.family = value
		default:
			return opts, fmt.Errorf("unsupported adapter option %q", flag)
		}
	}
	if opts.family == "" && (opts.defaultChoice || len(opts.ports) == 0) {
		return opts, errors.New("use --implements PORT[,PORT], or --family NAME to add a candidate")
	}
	if opts.family != "" && opts.bind {
		return opts, errors.New("a provider family binds all candidate ports; omit --bind")
	}
	return opts, nil
}

func adapterFamily(feature, name string, opts *adapterOptions, modules []declarations.Module) (*declarations.Family, error) {
	if opts.family == "" {
		return nil, nil
	}
	for _, module := range modules {
		if module.Name != feature {
			continue
		}
		for _, family := range module.Families {
			if family.Name != opts.family {
				continue
			}
			for _, candidate := range family.Candidates {
				if candidate.Name == name {
					return nil, fmt.Errorf("provider family %s already has candidate %s", opts.family, name)
				}
			}
			names := make([]string, 0, len(family.Ports))
			for _, port := range family.Ports {
				if port.Package != module.Path+"/ports/outbound" {
					return nil, fmt.Errorf("provider family %s contains a port outside this module's outbound contracts", opts.family)
				}
				names = append(names, port.Name)
			}
			if len(opts.ports) > 0 && !slices.Equal(sortedNames(opts.ports), sortedNames(names)) {
				return nil, fmt.Errorf("candidate ports must match every port in family %s", opts.family)
			}
			opts.ports = names
			return &family, nil
		}
	}
	if len(opts.ports) == 0 {
		return nil, fmt.Errorf("new provider family %s requires --implements PORT[,PORT]", opts.family)
	}
	return nil, nil
}

func sortedNames(values []string) []string {
	result := slices.Clone(values)
	slices.Sort(result)
	return result
}

func (g generation) planAdapterFamily(feature, name string, opts adapterOptions, family *declarations.Family, constructorPath string) ([]filetree.Change, error) {
	base := featureDir(feature)
	file := filepath.Join(base, "family_"+opts.family+".go")
	familySymbol := "groot" + title(opts.family) + "Family"
	selector := familySymbol + "Choice"
	if family != nil {
		change, err := g.extendFamily(file, name, constructorPath, opts.defaultChoice, opts.driver == "postgres")
		return []filetree.Change{change}, err
	}
	pkg, err := g.packageName(base, "feature")
	if err != nil {
		return nil, err
	}
	var ports strings.Builder
	for _, port := range opts.ports {
		fmt.Fprintf(&ports, "groot.Port[outbound.%s](),\n", port)
	}
	candidateConfig := ""
	if opts.driver == "postgres" {
		candidateConfig = ".Config(candidate.Config)"
	}
	defaultOption := ""
	if opts.defaultChoice {
		defaultOption = fmt.Sprintf(", c.Default(%q)", name)
	}
	data := fmt.Sprintf(`package %s
import (
 groot %q
 c %q
 outbound %q
 candidate %q
)
var %s = c.Provider[any](%q,c.Values(%q)%s)
var %s = groot.Family(%q).As(
%s
).Providers(
 groot.Provide(candidate.New%s).Named(%q)%s,
).Select(%s)
`, pkg, runtimeModule, runtimeModule+"/config", g.featurePath(feature)+"ports/outbound", constructorPath,
		selector, opts.family+".provider", name, defaultOption, familySymbol, opts.family, ports.String(), title(name), name, candidateConfig, selector)
	changes, err := g.createFiles(base, []source{{filepath.Base(file), data}})
	if err != nil {
		return nil, err
	}
	module, err := g.familyModule(feature, familySymbol)
	if err != nil {
		return nil, err
	}
	config, err := g.familyConfig(feature, pkg, selector)
	if err != nil {
		return nil, err
	}
	return append(append(changes, module...), config), nil
}

func (g generation) familyModule(feature, symbol string) ([]filetree.Change, error) {
	file := filepath.Join(featureDir(feature), "module.go")
	image, err := filetree.Read(g.root, file)
	if err != nil {
		return nil, err
	}
	if image.Exists() {
		imageUpdate, err := insertModuleFamily(image.Data, symbol)
		if err != nil {
			return nil, err
		}
		return []filetree.Change{{Path: file, Old: image, New: filetree.ExistingFile(imageUpdate, image.Mode)}}, nil
	}
	layout, err := g.layout(nil, false)
	if err != nil {
		return nil, err
	}
	changes, err := g.createModule(feature, layout)
	if err != nil {
		return nil, err
	}
	for index := range changes {
		if changes[index].Path == file {
			changes[index].New.Data, err = insertModuleFamily(changes[index].New.Data, symbol)
			if err != nil {
				return nil, err
			}
		}
	}
	return changes, nil
}

func insertModuleFamily(data []byte, symbol string) ([]byte, error) {
	set, file, err := parseSource(data)
	if err != nil {
		return nil, err
	}
	groot := declaredImports(file)[runtimeModule]
	for _, decl := range file.Decls {
		gen, ok := decl.(*ast.GenDecl)
		if !ok {
			continue
		}
		for _, spec := range gen.Specs {
			value, ok := spec.(*ast.ValueSpec)
			if !ok || len(value.Names) != 1 || value.Names[0].Name != "Module" || len(value.Values) != 1 {
				continue
			}
			module, ok := value.Values[0].(*ast.CompositeLit)
			if !ok {
				continue
			}
			for _, element := range module.Elts {
				field, ok := element.(*ast.KeyValueExpr)
				if !ok {
					continue
				}
				id, ok := field.Key.(*ast.Ident)
				if !ok || id.Name != "Families" {
					continue
				}
				families, ok := field.Value.(*ast.CompositeLit)
				if !ok {
					return nil, errors.New("add family to the module's handwritten Families declaration")
				}
				return appendElements(data, set, families.Rbrace, families.Elts, symbol), nil
			}
			return appendElements(data, set, module.Rbrace, module.Elts, fmt.Sprintf("Families: []%s.ProviderFamily{%s}", groot, symbol)), nil
		}
	}
	return nil, errors.New("expected a static groot.Module declaration")
}

func (g generation) familyConfig(feature, pkg, selector string) (filetree.Change, error) {
	path := filepath.Join(featureDir(feature), "config.go")
	origin, err := filetree.Read(g.root, path)
	if err != nil {
		return filetree.Change{}, err
	}
	if !origin.Exists() {
		files, err := g.createFiles(featureDir(feature), []source{{"config.go", fmt.Sprintf("package %s\nimport c %q\nvar Config=c.Group(%q,%s)\n", pkg, runtimeModule+"/config", feature, selector)}})
		if err != nil {
			return filetree.Change{}, err
		}
		return files[0], nil
	}
	set, file, err := parseSource(origin.Data)
	if err != nil {
		return filetree.Change{}, err
	}
	c := declaredImports(file)[runtimeModule+"/config"]
	for _, decl := range file.Decls {
		gen, ok := decl.(*ast.GenDecl)
		if !ok {
			continue
		}
		for _, spec := range gen.Specs {
			value, ok := spec.(*ast.ValueSpec)
			if !ok || len(value.Names) != 1 || value.Names[0].Name != "Config" || len(value.Values) != 1 {
				continue
			}
			group, ok := value.Values[0].(*ast.CallExpr)
			if !ok || !selectorOf(group.Fun, c, "Group") {
				break
			}
			data := appendCallArg(origin.Data, set, group, selector)
			return filetree.Change{Path: path, Old: origin, New: filetree.ExistingFile(data, origin.Mode)}, nil
		}
	}
	return filetree.Change{}, fmt.Errorf("%s: add the provider selector to the handwritten Config group", path)
}

func (g generation) extendFamily(path, name, constructorPath string, makeDefault, configured bool) (filetree.Change, error) {
	origin, err := filetree.Read(g.root, path)
	if err != nil {
		return filetree.Change{}, err
	}
	if !origin.Exists() {
		return filetree.Change{}, fmt.Errorf("%s is missing; add the candidate to the handwritten provider family", path)
	}
	data, aliases, err := ensureImports(origin.Data, map[string]string{constructorPath: "out" + title(name)})
	if err != nil {
		return filetree.Change{}, err
	}
	set, file, err := parseSource(data)
	if err != nil {
		return filetree.Change{}, err
	}
	groot, c := aliases[runtimeModule], aliases[runtimeModule+"/config"]
	providers, values, selector, defaultValue := familyCalls(file, c)
	if providers == nil || values == nil || selector == nil {
		return filetree.Change{}, fmt.Errorf("%s: provider family and selector must use static declarations", path)
	}
	entry := fmt.Sprintf("%s.Provide(%s.New%s).Named(%q)", groot, aliases[constructorPath], title(name), name)
	if configured {
		entry += fmt.Sprintf(".Config(%s.Config)", aliases[constructorPath])
	}
	data = appendCallArg(data, set, providers, entry)
	set, file, err = parseSource(data)
	if err != nil {
		return filetree.Change{}, err
	}
	_, values, _, _ = familyCalls(file, c)
	data = appendCallArg(data, set, values, strconv.Quote(name))
	if makeDefault {
		set, file, err = parseSource(data)
		if err != nil {
			return filetree.Change{}, err
		}
		_, _, selector, defaultValue = familyCalls(file, c)
		if defaultValue == nil {
			data = appendCallArg(data, set, selector, fmt.Sprintf("%s.Default(%q)", c, name))
		} else {
			start, end := set.Position(defaultValue.Pos()).Offset, set.Position(defaultValue.End()).Offset
			data = []byte(string(data[:start]) + strconv.Quote(name) + string(data[end:]))
		}
	}
	return filetree.Change{Path: path, Old: origin, New: filetree.ExistingFile(data, origin.Mode)}, nil
}

func familyCalls(file *ast.File, alias string) (providers, values, selector *ast.CallExpr, defaultValue ast.Expr) {
	ast.Inspect(file, func(node ast.Node) bool {
		call, ok := node.(*ast.CallExpr)
		if !ok {
			return true
		}
		target := call.Fun
		if indexed, ok := target.(*ast.IndexExpr); ok {
			target = indexed.X
		}
		reference, ok := target.(*ast.SelectorExpr)
		if !ok {
			return true
		}
		switch {
		case reference.Sel.Name == "Providers":
			providers = call
		case selectorOf(reference, alias, "Provider"):
			selector = call
		case selectorOf(reference, alias, "Values"):
			values = call
		case selectorOf(reference, alias, "Default") && len(call.Args) == 1:
			defaultValue = call.Args[0]
		}
		return true
	})
	return
}
