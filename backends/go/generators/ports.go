package scaffold

import (
	"errors"
	"fmt"
	"go/parser"
	"go/token"
	"go/types"
	"maps"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"

	"github.com/techsavvyash/groot/backends/go/declarations"
	gosource "github.com/techsavvyash/groot/backends/go/source"
	"github.com/techsavvyash/groot/internal/filetree"
)

var portSymbol = regexp.MustCompile(`^[A-Z][A-Za-z0-9_]*$`)

func selectedPort(text string) (string, error) {
	if namePattern.MatchString(text) {
		return title(text), nil
	}
	if portSymbol.MatchString(text) {
		return text, nil
	}
	return "", fmt.Errorf("invalid port name %q; use an exported interface or lower-case kebab-case", text)
}

func (g generation) packageFiles(dir string) ([]string, error) {
	if err := filetree.CheckDirectory(g.root, dir); err != nil {
		return nil, err
	}
	handle, err := g.root.Open(dir)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	defer handle.Close()
	entries, err := handle.ReadDir(-1)
	if err != nil {
		return nil, err
	}
	var files []string
	for _, entry := range entries {
		name := entry.Name()
		if !entry.IsDir() && strings.HasSuffix(name, ".go") && !strings.HasSuffix(name, "_test.go") {
			files = append(files, filepath.Join(dir, name))
		}
	}
	slices.Sort(files)
	return files, nil
}

func (g generation) packageName(dir, fallback string) (string, error) {
	files, err := g.packageFiles(dir)
	if err != nil {
		return "", err
	}
	for _, path := range files {
		data, err := filetree.Read(g.root, path)
		if err != nil {
			return "", err
		}
		file, err := parser.ParseFile(token.NewFileSet(), path, data.Data, parser.PackageClauseOnly)
		if err != nil {
			return "", err
		}
		return file.Name.Name, nil
	}
	return fallback, nil
}

func (g generation) noType(dir, symbol string) error {
	files, err := g.packageFiles(dir)
	if err != nil {
		return err
	}
	for _, path := range files {
		data, err := filetree.Read(g.root, path)
		if err != nil {
			return err
		}
		_, parsed, err := parseSource(data.Data)
		if err != nil {
			return err
		}
		if parsed.Scope.Lookup(symbol) != nil {
			return fmt.Errorf("%s already declares %s", path, symbol)
		}
	}
	return nil
}

func (g generation) planPort(feature, name, direction string) ([]filetree.Change, error) {
	dir := filepath.Join(featureDir(feature), "ports", direction)
	pkg, err := g.packageName(dir, direction)
	if err != nil {
		return nil, err
	}
	symbol := title(name)
	if err := g.noType(dir, symbol); err != nil {
		return nil, err
	}
	methods := "Execute(ctx context.Context, value string) (string,error)"
	if direction == "outbound" {
		methods = `Save(ctx context.Context, key, value string) error
Load(ctx context.Context, key string) (value string, found bool, err error)`
	}
	declaration := fmt.Sprintf("package %s\n\nimport \"context\"\n\n// %s is a %s port for %s.\ntype %s interface {\n%s\n}\n", pkg, symbol,
		map[string]string{"inbound": "consumer-facing", "outbound": "dependency"}[direction], name, symbol, methods)
	return g.createFiles(dir, []source{{name + ".go", declaration}})
}

type outboundContract struct {
	names    []string
	pkg      string
	contract *types.Interface
}

func (g generation) outboundInterfaces(feature string, names []string) (string, []*types.Interface, error) {
	pkgPath := g.featurePath(feature) + "ports/outbound"
	pkgs, err := gosource.Load(g.dir, pkgPath)
	if err != nil {
		return "", nil, err
	}
	pkg := pkgs[0]
	if len(pkg.Errors) != 0 {
		return "", nil, fmt.Errorf("could not load outbound ports: %s", pkg.Errors[0])
	}
	if err := gosource.Ready(pkg); err != nil {
		return "", nil, err
	}
	interfaces := make([]*types.Interface, 0, len(names))
	for _, symbol := range names {
		object, valid := pkg.Types.Scope().Lookup(symbol).(*types.TypeName)
		if !valid {
			return "", nil, fmt.Errorf("outbound port %s is missing; generate or declare it first", symbol)
		}
		typ, valid := types.Unalias(object.Type()).(*types.Named)
		if !valid || typ.TypeParams().Len() != 0 {
			return "", nil, fmt.Errorf("outbound port %s must be a named non-generic interface", symbol)
		}
		contract, valid := typ.Underlying().(*types.Interface)
		if !valid || !contract.IsMethodSet() {
			return "", nil, fmt.Errorf("outbound port %s is not a value interface", symbol)
		}
		for method := range contract.Methods() {
			if !method.Exported() {
				return "", nil, fmt.Errorf("outbound port %s has a private method", symbol)
			}
		}
		interfaces = append(interfaces, contract)
	}
	return pkgPath, interfaces, nil
}

func (g generation) contract(feature string, names []string) (outboundContract, error) {
	pkgPath, interfaces, err := g.outboundInterfaces(feature, names)
	if err != nil {
		return outboundContract{}, err
	}
	methods := map[string]*types.Func{}
	for _, contract := range interfaces {
		for method := range contract.Methods() {
			if previous := methods[method.Name()]; previous != nil && !types.Identical(previous.Type(), method.Type()) {
				return outboundContract{}, fmt.Errorf("outbound ports have incompatible signatures for %s", method.Name())
			}
			methods[method.Name()] = method
		}
	}
	return outboundContract{names: names, pkg: pkgPath, contract: types.NewInterfaceType(slices.Collect(maps.Values(methods)), nil).Complete()}, nil
}

func (g generation) planAdapter(feature, name string, opts adapterOptions) ([]filetree.Change, error) {
	dir := filepath.Join(featureDir(feature), "adapters", "outbound", name)
	pkgName, err := g.packageName(dir, "adapter")
	if err != nil {
		return nil, err
	}
	symbol := title(name)
	if err := g.noType(dir, symbol); err != nil {
		return nil, err
	}
	if err := g.noType(dir, "New"+symbol); err != nil {
		return nil, err
	}
	modules, err := declarations.Read(g.dir)
	if err != nil {
		return nil, err
	}
	family, err := adapterFamily(feature, name, &opts, modules)
	if err != nil {
		return nil, err
	}
	contract, err := g.contract(feature, opts.ports)
	if err != nil {
		return nil, err
	}
	if opts.bind || opts.family != "" {
		for _, mod := range modules {
			for _, provider := range mod.Providers {
				for _, port := range provider.Ports {
					if port.Package == contract.pkg && slices.Contains(contract.names, port.Name) {
						return nil, fmt.Errorf("%s already has a provider; edit its binding to select another implementation", port.Name)
					}
				}
			}
			for _, other := range mod.Families {
				if mod.Name == feature && other.Name == opts.family {
					continue
				}
				for _, port := range other.Ports {
					if port.Package == contract.pkg && slices.Contains(contract.names, port.Name) {
						return nil, fmt.Errorf("%s belongs to provider family %s; declare the candidate there", port.Name, other.Name)
					}
				}
			}
		}
	}

	paths := map[string]string{"PKG": pkgName, "SYMBOL": symbol, "PORT_PATH": contract.pkg}
	replace := func(s string) string {
		for _, key := range []string{"PORT_PATH", "SYMBOL", "PKG"} {
			s = strings.ReplaceAll(s, key, paths[key])
		}
		return s
	}
	var files []source
	if opts.driver == "postgres" {
		files, err = postgresFiles(pkgName, symbol, feature, name, contract, opts.family != "")
		if err != nil {
			return nil, err
		}
	} else {
		adapter, test := memoryAdapter, memoryAdapterTest
		if !isMemoryContract(contract.contract) || (name != "memory" && !strings.HasPrefix(name, "memory-")) {
			adapter = scaffoldAdapter(pkgName, symbol, contract)
			test = adapterTest
		} else {
			adapter = strings.Replace(replace(adapter), "CONTRACT_ASSERTIONS", adapterAssertions(symbol, contract.names), 1)
		}
		files = []source{{name + ".go", adapter}, {name + "_test.go", replace(test)}}
	}
	changes, err := g.createFiles(dir, files)
	if err != nil {
		return nil, err
	}
	if opts.driver == "postgres" {
		dependencies, err := g.postgresDependencies()
		if err != nil {
			return nil, err
		}
		changes = append(changes, dependencies...)
	}

	constructorPath := g.featurePath(feature) + "adapters/outbound/" + name
	if opts.family != "" {
		familyChanges, err := g.planAdapterFamily(feature, name, opts, family, constructorPath)
		return append(changes, familyChanges...), err
	}
	if !opts.bind {
		return changes, nil
	}
	if opts.driver == "postgres" {
		config, err := g.bindPostgresConfig(feature, name, constructorPath)
		if err != nil {
			return nil, err
		}
		changes = append(changes, config)
	}
	if len(contract.names) > 1 {
		return nil, errors.New("bind multiple outbound ports through a provider family")
	}
	binding := providerBinding{
		constructorPath: constructorPath, constructorAlias: "out" + symbol, constructor: "New" + symbol,
		portPath: contract.pkg, portAlias: "outbound", port: contract.names[0],
	}
	module, err := g.planBinding(feature, binding)
	if err != nil {
		return nil, err
	}
	return append(changes, module...), nil
}

func isMemoryContract(contract *types.Interface) bool {
	if contract.NumMethods() != 2 {
		return false
	}
	methods := map[string]string{"Save": "func(context.Context, string, string) error", "Load": "func(context.Context, string) (string, bool, error)"}
	for index := 0; index < contract.NumMethods(); index++ {
		method := contract.Method(index)
		sig := method.Signature()
		unnamed := func(tuple *types.Tuple) *types.Tuple {
			items := make([]*types.Var, 0, tuple.Len())
			for index := 0; index < tuple.Len(); index++ {
				items = append(items, types.NewVar(token.NoPos, nil, "", tuple.At(index).Type()))
			}
			return types.NewTuple(items...)
		}
		copy := types.NewSignatureType(nil, nil, nil, unnamed(sig.Params()), unnamed(sig.Results()), sig.Variadic())
		if methods[method.Name()] != copy.String() {
			return false
		}
	}
	return true
}

func scaffoldAdapter(pkgName, symbol string, contract outboundContract) string {
	imports := map[string]string{contract.pkg: "outbound"}
	used := map[string]bool{"outbound": true}
	qualify := func(pkg *types.Package) string {
		if alias := imports[pkg.Path()]; alias != "" {
			return alias
		}
		alias := pkg.Name()
		for index := 2; used[alias]; index++ {
			alias = fmt.Sprintf("%s%d", pkg.Name(), index)
		}
		imports[pkg.Path()] = alias
		used[alias] = true
		return alias
	}
	var methods strings.Builder
	for index := 0; index < contract.contract.NumMethods(); index++ {
		method := contract.contract.Method(index)
		sig := method.Signature()
		params := make([]string, 0, sig.Params().Len())
		for i := 0; i < sig.Params().Len(); i++ {
			typ := sig.Params().At(i).Type()
			prefix := ""
			if sig.Variadic() && i == sig.Params().Len()-1 {
				typ = typ.(*types.Slice).Elem()
				prefix = "..."
			}
			params = append(params, prefix+types.TypeString(typ, qualify))
		}
		results := make([]string, 0, sig.Results().Len())
		values := make([]string, 0, sig.Results().Len())
		var body strings.Builder
		returnsError := false
		for i := 0; i < sig.Results().Len(); i++ {
			typ := sig.Results().At(i).Type()
			name := types.TypeString(typ, qualify)
			results = append(results, name)
			if types.Identical(typ, types.Universe.Lookup("error").Type()) {
				alias := qualify(types.NewPackage("errors", "errors"))
				values = append(values, fmt.Sprintf("%s.New(%q)", alias, symbol+"."+method.Name()+" is not implemented"))
				returnsError = true
			} else {
				fmt.Fprintf(&body, "var zero%d %s\n", i, name)
				values = append(values, fmt.Sprintf("zero%d", i))
			}
		}
		fmt.Fprintf(&methods, "func (*%s) %s(%s)", symbol, method.Name(), strings.Join(params, ", "))
		if len(results) > 0 {
			fmt.Fprintf(&methods, " (%s)", strings.Join(results, ", "))
		}
		if returnsError {
			fmt.Fprintf(&methods, " {\n%sreturn %s\n}\n", body.String(), strings.Join(values, ", "))
		} else {
			fmt.Fprintf(&methods, " { panic(%q) }\n", symbol+"."+method.Name()+" is not implemented")
		}
	}
	var header strings.Builder
	fmt.Fprintf(&header, "package %s\nimport (\n", pkgName)
	for _, pkg := range slices.Sorted(maps.Keys(imports)) {
		fmt.Fprintf(&header, "%s %q\n", imports[pkg], pkg)
	}
	fmt.Fprintf(&header, ")\n\n%s\ntype %s struct{}\nfunc New%s() *%s {return &%s{}}\n", adapterAssertions(symbol, contract.names), symbol, symbol, symbol, symbol)
	return header.String() + methods.String()
}

func adapterAssertions(symbol string, names []string) string {
	var result strings.Builder
	for _, name := range names {
		fmt.Fprintf(&result, "var _ outbound.%s = (*%s)(nil)\n", name, symbol)
	}
	return result.String()
}

const memoryAdapter = `package PKG

import (
 "context"
 "sync"
 outbound "PORT_PATH"
)

CONTRACT_ASSERTIONS

type SYMBOL struct {
 mutex sync.RWMutex
 values map[string]string
}

func NewSYMBOL() *SYMBOL {return &SYMBOL{values:make(map[string]string)}}

func (a *SYMBOL) Save(ctx context.Context,key,value string) error {
 if err:=ctx.Err();err!=nil{return err}
 a.mutex.Lock()
 defer a.mutex.Unlock()
 if a.values==nil {a.values=make(map[string]string)}
 a.values[key]=value
 return nil
}

func (a *SYMBOL) Load(ctx context.Context,key string)(string,bool,error) {
 if err:=ctx.Err();err!=nil{return "",false,err}
 a.mutex.RLock()
 defer a.mutex.RUnlock()
 value,found:=a.values[key]
 return value,found,nil
}
`

const memoryAdapterTest = `package PKG

import ("context";"errors";"testing")

func TestSYMBOLContract(t *testing.T) {
 store, isolated:=NewSYMBOL(),NewSYMBOL()
 if _,found,err:=store.Load(t.Context(),"quote");found||err!=nil{t.Fatalf("missing key: %v, %v",found,err)}
 if err:=store.Save(t.Context(),"quote","accepted");err!=nil{t.Fatal(err)}
 if value,found,err:=store.Load(t.Context(),"quote");value!="accepted"||!found||err!=nil{t.Fatalf("saved key: %q, %v, %v",value,found,err)}
 if _,found,err:=isolated.Load(t.Context(),"quote");found||err!=nil{t.Fatalf("isolated store: %v, %v",found,err)}
 ctx,cancel:=context.WithCancel(t.Context())
 cancel()
 if err:=store.Save(ctx,"quote","rejected");!errors.Is(err,context.Canceled){t.Fatalf("canceled write: %v",err)}
}
`

const adapterTest = `package PKG
import "testing"

func TestNewSYMBOL(t *testing.T) {
 if NewSYMBOL()==nil {t.Fatal("constructor returned nil")}
}
`
