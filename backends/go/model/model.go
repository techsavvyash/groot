// Package model extracts the version 2 application graph from native Go source.
package model

import (
	"fmt"
	"github.com/techsavvyash/groot/internal/project"
	"go/ast"
	"go/token"
	"go/types"
	"path"
	"path/filepath"
	"slices"
	"sort"
	"strings"

	"github.com/techsavvyash/groot/backends/go/declarations"
	"github.com/techsavvyash/groot/backends/go/source"
	frameworkConfig "github.com/techsavvyash/groot/runtimes/go/config"
	"github.com/techsavvyash/groot/runtimes/go/fault"
	"golang.org/x/tools/go/packages"
)

type row map[string]any

var sections = []string{
	"modules", "ports", "providers", "requirements", "bindings", "families",
	"types", "operations", "hosts", "routes", "tools", "errors", "events",
	"workflows", "storage", "links", "telemetry", "diagnostics",
}

type reader struct {
	root           string
	packages       map[string]*packages.Package
	rows           map[string][]row
	incomplete     map[string]bool
	modules        map[string]row
	ports          map[string]row
	targets        map[string]string
	operations     map[string]row
	types          map[string]row
	definitions    map[string]frameworkConfig.Definition
	configBindings map[declarations.ConfigBinding]string
	initializers   map[types.Object]ast.Expr
	reachable      map[*ast.CallExpr]bool
	app            declarations.Application
	faults         map[types.Object]faultFact
	errorContracts []fault.OperationContract
	contractErrors []error
}

// Inspect extracts validated native declarations and annotates unsupported
// evidence. Configuration and application metadata are supplied by the caller.
func Inspect(root string) (map[string]any, error) {
	reader, err := inspect(root, nil, "./...", new(source.Loader))
	if err != nil {
		return nil, err
	}
	return reader.result(), nil
}

// ErrorContracts returns public declarations for native HTTP and MCP responses.
func ErrorContracts(root string) ([]fault.OperationContract, error) {
	return ErrorContractsWithLoader(root, nil, new(source.Loader))
}

// ErrorContractsForTransports projects public failures for enabled native hosts.
func ErrorContractsForTransports(root string, profile project.Transports) ([]fault.OperationContract, error) {
	return ErrorContractsWithLoader(root, &profile, new(source.Loader))
}

// ErrorContractsWithLoader shares the caller's read-only package evidence.
func ErrorContractsWithLoader(root string, profile *project.Transports, loader *source.Loader) ([]fault.OperationContract, error) {
	// The fault projection feeds Wire generation, which must be able to repair
	// an injector compiled against older port or provider declarations.
	reader, err := inspect(root, profile, "./internal/...", loader)
	if err != nil {
		return nil, err
	}
	return reader.errorContracts, nil
}

func inspect(root string, profile *project.Transports, pattern string, loader *source.Loader) (*reader, error) {
	src := declarations.SourceReader{Loader: loader}
	root, err := filepath.Abs(root)
	if err != nil {
		return nil, err
	}
	app, err := src.ReadApplication(root)
	if err != nil {
		return nil, err
	}
	modules, err := src.Read(root)
	if err != nil {
		return nil, err
	}
	definitions, configBindings, err := src.ReadConfigBindings(root)
	if err != nil {
		return nil, err
	}
	pkgs, err := loader.Load(root, pattern)
	if err != nil {
		return nil, fmt.Errorf("load Go project sources: %w", err)
	}
	slices.SortFunc(pkgs, func(a, b *packages.Package) int { return strings.Compare(a.PkgPath, b.PkgPath) })
	r := reader{
		root: root, packages: make(map[string]*packages.Package), rows: make(map[string][]row),
		incomplete: make(map[string]bool), modules: make(map[string]row), ports: make(map[string]row),
		targets: make(map[string]string), operations: make(map[string]row), types: make(map[string]row),
		definitions: make(map[string]frameworkConfig.Definition), initializers: make(map[types.Object]ast.Expr), configBindings: configBindings, app: app, faults: make(map[types.Object]faultFact),
	}
	for _, section := range sections {
		r.rows[section] = []row{}
	}
	for _, section := range []string{"events", "workflows", "storage", "links", "telemetry"} {
		// Native extraction supplies no inventory for declaration-driven facts.
		delete(r.rows, section)
	}
	for _, def := range definitions {
		r.definitions[def.Key] = def
	}
	for _, pkg := range pkgs {
		if len(pkg.Errors) > 0 {
			return nil, fmt.Errorf("%s: Go application source does not type-check; check go.mod and run go mod tidy", pkg.Errors[0].Pos)
		}
		if err := source.Ready(pkg); err != nil {
			return nil, err
		}
		r.packages[pkg.PkgPath] = pkg
		for _, init := range pkg.TypesInfo.InitOrder {
			if len(init.Lhs) == 1 {
				r.initializers[init.Lhs[0]] = init.Rhs
			}
		}
	}
	for _, module := range modules {
		r.readModule(module)
	}
	for _, pkg := range pkgs {
		r.discoverPorts(pkg)
	}
	r.moduleExports(modules)
	for _, module := range modules {
		r.declareProviders(module)
	}
	for _, module := range modules {
		r.readRequirements(module)
	}
	if app.Explicit {
		r.reachable = declarations.ReachableCalls(pkgs, modules)
	}
	r.hosts()
	for _, pkg := range pkgs {
		r.discoverFaults(pkg)
	}
	for _, pkg := range pkgs {
		r.discoverTransports(pkg, profile)
	}
	if len(r.contractErrors) > 0 {
		return nil, r.contractErrors[0]
	}
	for _, entity := range r.types {
		r.rows["types"] = append(r.rows["types"], entity)
	}
	r.checkCycles()
	return &r, nil
}

func (r *reader) contractFailure(source row, message string) {
	if source == nil {
		r.contractErrors = append(r.contractErrors, fmt.Errorf("%s", message))
		return
	}
	r.contractErrors = append(r.contractErrors, fmt.Errorf("%s:%d:%d: %s", source["file"], source["line"], source["column"], message))
}

func (r *reader) result() map[string]any {
	result := make(map[string]any, len(sections)+1)
	incomplete := make([]string, 0, len(r.incomplete))
	for section, missing := range r.incomplete {
		if missing {
			incomplete = append(incomplete, section)
		}
	}
	sort.Strings(incomplete)
	result["incomplete"] = incomplete
	for key, values := range r.rows {
		sort.SliceStable(values, func(i, j int) bool {
			return sortKey(values[i]) < sortKey(values[j])
		})
		normalized := make([]map[string]any, len(values))
		for index, value := range values {
			normalized[index] = value
		}
		result[key] = normalized
	}
	return result
}

func sortKey(value row) string {
	if id, ok := value["id"].(string); ok {
		return id
	}
	if id, ok := value["requirementId"].(string); ok {
		return id
	}
	return fmt.Sprintf("%s/%s/%v/%s", value["rule"], value["entityId"], value["source"], value["message"])
}

func (r *reader) source(pkg *packages.Package, pos token.Pos) row {
	if pkg == nil || !pos.IsValid() {
		return nil
	}
	position := pkg.Fset.PositionFor(pos, false)
	return r.location(position)
}

func (r *reader) location(position token.Position) row {
	file := position.Filename
	if filepath.IsAbs(file) {
		relative, err := filepath.Rel(r.root, file)
		if err != nil {
			return nil
		}
		file = relative
	}
	if !filepath.IsLocal(file) || position.Line < 1 {
		return nil
	}
	location := row{"file": filepath.ToSlash(file), "line": position.Line}
	if position.Column > 0 {
		location["column"] = position.Column
	}
	return location
}

func setSource(value row, source row) {
	if source != nil {
		value["source"] = source
	}
}

func (r *reader) diagnostic(rule, severity, message, entity string, source row) {
	value := row{"rule": rule, "severity": severity, "message": message}
	if entity != "" {
		value["entityId"] = entity
	}
	setSource(value, source)
	r.rows["diagnostics"] = append(r.rows["diagnostics"], value)
}

func featureOf(pkg string) (name, root string) {
	prefix, rest, found := strings.Cut(pkg, "/internal/")
	if !found || rest == "" {
		return "", ""
	}
	name, _, _ = strings.Cut(rest, "/")
	return name, prefix + "/internal/" + name
}

func (r *reader) module(name string, source row, declared bool) row {
	id := "module:" + name
	if existing := r.modules[id]; existing != nil {
		return existing
	}
	evidence := "inferred"
	if declared {
		evidence = "declared"
	}
	entity := row{"id": id, "imports": []string{}, "exports": []string{}, "evidence": evidence}
	setSource(entity, source)
	r.modules[id] = entity
	r.rows["modules"] = append(r.rows["modules"], entity)
	if !declared {
		r.incomplete["modules"] = true
	}
	return entity
}

func (r *reader) readModule(module declarations.Module) {
	entity := r.module(module.Name, r.location(module.Source), true)
	imports := make([]string, 0, len(module.Imports))
	for _, target := range module.Imports {
		imports = append(imports, "module:"+target)
	}
	entity["imports"] = imports
}

// Mark exports after all explicit module records exist.
func (r *reader) moduleExports(modules []declarations.Module) {
	for _, module := range modules {
		exports := r.providerPorts(module.Exports)
		r.modules["module:"+module.Name]["exports"] = exports
		for _, id := range exports {
			r.ports[id]["visibility"] = "exported"
		}
	}
}

func portID(pkg, name string) (id, module, direction string) {
	module, root := featureOf(pkg)
	direction = path.Base(pkg)
	if root == "" || (direction != "inbound" && direction != "outbound") || pkg != root+"/ports/"+direction {
		return "", "", ""
	}
	return "port:" + module + "/" + direction + "/" + name, module, direction
}

func (r *reader) discoverPorts(pkg *packages.Package) {
	if id, _, _ := portID(pkg.PkgPath, "_"); id == "" {
		return
	}
	for _, name := range pkg.Types.Scope().Names() {
		object, ok := pkg.Types.Scope().Lookup(name).(*types.TypeName)
		if !ok || !object.Exported() || !types.IsInterface(object.Type()) {
			continue
		}
		r.port(pkg.PkgPath, name)
	}
}

func (r *reader) port(pkgPath, name string) string {
	id, module, direction := portID(pkgPath, name)
	if id == "" || r.ports[id] != nil {
		return id
	}
	owner := r.module(module, nil, false)
	entity := row{"id": id, "moduleId": owner["id"], "direction": direction, "visibility": "private", "evidence": "native"}
	if pkg := r.packages[pkgPath]; pkg != nil {
		if object := pkg.Types.Scope().Lookup(name); object != nil {
			setSource(entity, r.source(pkg, object.Pos()))
			if contract, ok := object.Type().Underlying().(*types.Interface); ok {
				entity["methods"] = r.methods(module, contract)
			}
		}
	}
	r.ports[id] = entity
	r.rows["ports"] = append(r.rows["ports"], entity)
	return id
}

func (r *reader) methods(module string, contract *types.Interface) []row {
	methods := make([]row, 0, contract.NumMethods())
	for index := 0; index < contract.NumMethods(); index++ {
		method := contract.Method(index)
		signature := method.Signature()
		inputs := r.tupleTypes(module, "domain", signature.Params())
		outputs := r.tupleTypes(module, "domain", signature.Results())
		methods = append(methods, row{"name": method.Name(), "inputs": inputs, "outputs": outputs})
	}
	return methods
}

func (r *reader) tupleTypes(module, space string, tuple *types.Tuple) []string {
	result := make([]string, 0, tuple.Len())
	for index := 0; index < tuple.Len(); index++ {
		typ := tuple.At(index).Type()
		if standardControlType(typ) {
			continue
		}
		result = append(result, r.describeType(module, space, typ))
	}
	return result
}
