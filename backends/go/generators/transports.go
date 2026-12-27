package scaffold

import (
	"errors"
	"fmt"
	"go/types"
	"path/filepath"
	"regexp"
	"slices"
	"strings"

	"github.com/techsavvyash/groot/backends/go/declarations"
	gosource "github.com/techsavvyash/groot/backends/go/source"
	"github.com/techsavvyash/groot/internal/filetree"
	"github.com/techsavvyash/groot/runtimes/go/transport"
)

type transportOptions struct {
	ports, operations                  []string
	controllerFields                   []string
	controller, method, path, toolName string
	explicitPorts                      bool
}

var generatedRouteSegment = regexp.MustCompile(`^[A-Za-z0-9._~-]*$`)
var generatedToolName = regexp.MustCompile(`^[A-Za-z0-9_.-]{1,128}$`)

func validGeneratedRoute(path string) bool {
	if transport.ReservedPath(path) || len(path) > 512 || !strings.HasPrefix(path, "/") || strings.Contains(path, "//") {
		return false
	}
	for _, part := range strings.Split(path, "/") {
		if part == "." || part == ".." || !generatedRouteSegment.MatchString(part) {
			return false
		}
	}
	return true
}

func parseTransportArgs(args []string, kind, feature, name string) (transportOptions, error) {
	var opts transportOptions
	for len(args) > 0 {
		flag, value, inline := strings.Cut(args[0], "=")
		args = args[1:]
		if !inline {
			if len(args) == 0 || strings.HasPrefix(args[0], "--") {
				return opts, fmt.Errorf("%s requires a value", flag)
			}
			value, args = args[0], args[1:]
		}
		switch flag {
		case "--uses":
			opts.explicitPorts = true
			for entry := range strings.SplitSeq(value, ",") {
				port, err := selectedPort(entry)
				if err != nil {
					return opts, err
				}
				if slices.Contains(opts.ports, port) {
					return opts, fmt.Errorf("duplicate inbound port %s", port)
				}
				opts.ports = append(opts.ports, port)
			}
		case "--controller":
			if !namePattern.MatchString(value) && !portSymbol.MatchString(value) || opts.controller != "" {
				return opts, errors.New("--controller requires one controller name")
			}
			if namePattern.MatchString(value) {
				value = title(value)
			}
			opts.controller = value
		case "--method":
			if kind != "http" || opts.method != "" || !slices.Contains([]string{"GET", "POST", "PUT", "PATCH", "DELETE"}, value) {
				return opts, errors.New("--method requires one of GET, POST, PUT, PATCH or DELETE on an HTTP handler")
			}
			opts.method = value
		case "--path":
			if kind != "http" || opts.path != "" || !validGeneratedRoute(value) {
				return opts, errors.New("--path requires one literal HTTP path without parameters")
			}
			opts.path = value
		case "--name":
			if kind != "mcp" || opts.toolName != "" || !generatedToolName.MatchString(value) {
				return opts, errors.New("--name requires one valid MCP tool name")
			}
			opts.toolName = value
		default:
			return opts, fmt.Errorf("unsupported transport option %q", flag)
		}
	}
	if len(opts.ports) == 0 {
		opts.ports = []string{title(name)}
	}
	if opts.method == "" {
		opts.method = "POST"
	}
	if opts.path == "" {
		opts.path = "/v1/" + feature + "/" + name
	}
	return opts, nil
}

func (g generation) planTransport(kind, feature, name string, args []string) ([]filetree.Change, error) {
	opts, err := parseTransportArgs(args, kind, feature, name)
	if err != nil {
		return nil, err
	}
	host, fallback := "httpapi", "httpapi"
	if kind == "mcp" {
		host, fallback = "mcp", "mcptools"
	}
	dir := filepath.Join(featureDir(feature), "adapters", "inbound", host)
	pkg, err := g.packageName(dir, fallback)
	if err != nil {
		return nil, err
	}
	if err := g.noType(dir, "Register"+title(name)); err != nil {
		return nil, err
	}
	ports, err := g.verifyInboundPorts(feature, opts.ports)
	if err != nil {
		return nil, err
	}
	for _, operation := range ports.operations {
		if operation != declarations.OperationID(feature, name) && !slices.Contains(opts.operations, operation) {
			opts.operations = append(opts.operations, operation)
		}
	}
	echo := !slices.ContainsFunc(ports.contracts, func(port *types.Interface) bool { return !echoMethod(port) })
	if len(args) == 0 && pkg == fallback && echo && len(opts.operations) == 0 {
		files := httpFiles
		if kind == "mcp" {
			files = mcpFiles
		}
		substitute := g.substitutions(feature, name)
		generated := make([]source, 0, len(files))
		for _, file := range files {
			generated = append(generated, source{substitute.Replace(file.path), substitute.Replace(file.body)})
		}
		changes, err := g.createFiles(featureDir(feature), generated)
		if err != nil {
			return nil, err
		}
		return g.transportChanges(feature, kind, g.featurePath(feature)+"adapters/inbound/"+host, "Register"+title(name), changes)
	}
	adapterPath := g.featurePath(feature) + "adapters/inbound/" + host
	var projection *typedTransport
	if !echo {
		if len(opts.ports) != 1 || !opts.explicitPorts {
			return nil, errors.New("non-echo native handlers require one explicit --uses port; register a handwritten adapter to compose ports or choose a custom contract")
		}
		projection, err = projectTypedTransport(kind, title(name), ports.path, opts.ports[0], ports.contracts[0], opts.method)
		if err != nil {
			return nil, err
		}
	}
	var files []source
	if opts.controller != "" {
		fields, err := g.controllerFields(dir, adapterPath, ports.path, title(name), opts)
		if err != nil {
			return nil, err
		}
		if fields == nil {
			controllerFile := "controller_" + strings.ToLower(opts.controller) + ".go"
			files = append(files, source{controllerFile, nativeController(pkg, ports.path, opts)})
			for index := range opts.ports {
				opts.controllerFields = append(opts.controllerFields, transportArgument(index))
			}
		} else {
			opts.controllerFields = fields
		}
	}
	files = append(files, source{name + ".go", nativeTransport(kind, feature, name, pkg, ports.path, opts, projection)})
	changes, err := g.createFiles(dir, files)
	if err != nil {
		return nil, err
	}
	return g.transportChanges(feature, kind, adapterPath, "Register"+title(name), changes)
}

type inboundTransportPorts struct {
	path       string
	operations []string
	contracts  []*types.Interface
}

func (g generation) verifyInboundPorts(feature string, names []string) (inboundTransportPorts, error) {
	path := g.featurePath(feature) + "ports/inbound"
	modules, err := declarations.Read(g.dir)
	if err != nil {
		return inboundTransportPorts{}, err
	}
	provided := inboundPorts(modules, path)
	var module declarations.Module
	for _, candidate := range modules {
		if candidate.Path+"/ports/inbound" == path {
			module = candidate
			break
		}
	}
	files, err := g.packageFiles(featureDir(feature))
	if err != nil {
		return inboundTransportPorts{}, err
	}
	for _, file := range files {
		slug, ok := strings.CutPrefix(filepath.Base(file), "providers_")
		slug = strings.TrimSuffix(slug, ".go")
		if ok && namePattern.MatchString(slug) {
			provided[title(slug)] = true
		}
	}
	for _, name := range names {
		if !provided[name] {
			return inboundTransportPorts{}, fmt.Errorf("no declared provider for inbound port %s; generate or bind its service first", name)
		}
	}
	packages, err := gosource.Load(g.dir, path)
	if err != nil {
		return inboundTransportPorts{}, err
	}
	pkg := packages[0]
	if len(pkg.Errors) != 0 {
		return inboundTransportPorts{}, fmt.Errorf("load inbound ports: %s", pkg.Errors[0])
	}
	if err := gosource.Ready(pkg); err != nil {
		return inboundTransportPorts{}, err
	}
	result := inboundTransportPorts{path: path}
	for _, name := range names {
		object := pkg.Types.Scope().Lookup(name)
		if object == nil || !types.IsInterface(object.Type()) {
			return inboundTransportPorts{}, fmt.Errorf("inbound port %s is not a named interface", name)
		}
		result.contracts = append(result.contracts, object.Type().Underlying().(*types.Interface))
		operation := declarations.InboundOperation(module, name)
		if operation == "" {
			operation = declarations.OperationID(feature, name)
		}
		result.operations = append(result.operations, operation)
	}
	return result, nil
}

func echoMethod(port *types.Interface) bool {
	method := types.NewMethodSet(port).Lookup(nil, "Execute")
	if method == nil {
		return false
	}
	sig := method.Obj().Type().(*types.Signature)
	return sig.Params().Len() == 2 && sig.Results().Len() == 2 && !sig.Variadic() &&
		isContext(sig.Params().At(0).Type()) && types.Identical(sig.Params().At(1).Type(), types.Typ[types.String]) &&
		types.Identical(sig.Results().At(0).Type(), types.Typ[types.String]) && types.Identical(sig.Results().At(1).Type(), types.Universe.Lookup("error").Type())
}

func arguments(ports []string) (declared, values, fields string) {
	var d, v, f []string
	for index, port := range ports {
		arg := transportArgument(index)
		d = append(d, arg+" inbound."+port)
		v = append(v, arg)
		f = append(f, arg+" inbound."+port)
	}
	return strings.Join(d, ", "), strings.Join(v, ", "), strings.Join(f, "\n")
}

func transportArgument(index int) string { return fmt.Sprintf("port%d", index+1) }

func nativeController(pkg, path string, opts transportOptions) string {
	controller := opts.controller + "Controller"
	declared, values, fields := arguments(opts.ports)
	return fmt.Sprintf(`package %s
import inbound %q
type %s struct {
%s
}
func New%s(%s) *%s { return &%s{%s} }
`, pkg, path, controller, fields, controller, declared, controller, controller, values)
}

// A handwritten controller may rename or reorder its fields. Match the
// constructor parameters by declared port identity, then resolve stored fields
// by type without depending on the starter's names or filenames.
func (g generation) controllerFields(dir, adapterPath, portPath, action string, opts transportOptions) ([]string, error) {
	files, err := g.packageFiles(dir)
	if err != nil || len(files) == 0 {
		return nil, err
	}
	pkgs, err := gosource.Load(g.dir, adapterPath)
	if err != nil {
		return nil, err
	}
	pkg := pkgs[0]
	if len(pkg.Errors) != 0 {
		return nil, fmt.Errorf("load controller package: %s", pkg.Errors[0])
	}
	if err := gosource.Ready(pkg); err != nil {
		return nil, err
	}
	scope := pkg.Types.Scope()
	name := opts.controller + "Controller"
	object, constructor := scope.Lookup(name), scope.Lookup("New"+name)
	if object == nil && constructor == nil {
		return nil, nil
	}
	typeName, isType := object.(*types.TypeName)
	function, isFunction := constructor.(*types.Func)
	if !isType || !isFunction || typeName.IsAlias() {
		return nil, fmt.Errorf("controller %s must have a named struct and constructor New%s", name, name)
	}
	typeOfController := types.NewPointer(typeName.Type())
	fields, isStruct := typeName.Type().Underlying().(*types.Struct)
	signature := function.Signature()
	if !isStruct || signature.Variadic() || signature.TypeParams().Len() != 0 ||
		signature.Results().Len() != 1 || !types.Identical(signature.Results().At(0).Type(), typeOfController) {
		return nil, fmt.Errorf("controller constructor New%s must return *%s", name, name)
	}
	if signature.Params().Len() != len(opts.ports) {
		return nil, fmt.Errorf("controller %s already exists with different inbound ports", name)
	}
	if method := types.NewMethodSet(typeOfController).Lookup(pkg.Types, "Register"+action); method != nil {
		return nil, fmt.Errorf("controller %s already defines Register%s", name, action)
	}
	names := make([]string, 0, len(opts.ports))
	for index, port := range opts.ports {
		param, ok := types.Unalias(signature.Params().At(index).Type()).(*types.Named)
		if !ok || param.Obj().Pkg() == nil || param.Obj().Pkg().Path() != portPath || param.Obj().Name() != port {
			return nil, fmt.Errorf("controller %s already exists with different inbound ports", name)
		}
		var fieldName string
		for fieldIndex := 0; fieldIndex < fields.NumFields(); fieldIndex++ {
			field := fields.Field(fieldIndex)
			if field.Name() == "_" || !types.Identical(field.Type(), param) {
				continue
			}
			if fieldName != "" {
				return nil, fmt.Errorf("controller %s has multiple fields for inbound port %s", name, port)
			}
			fieldName = field.Name()
		}
		if fieldName == "" {
			return nil, fmt.Errorf("controller %s has no field for inbound port %s", name, port)
		}
		names = append(names, fieldName)
	}
	return names, nil
}

func nativeTransport(kind, feature, name, pkg, ports string, opts transportOptions, projection *typedTransport) string {
	action := title(name)
	tool := strings.ReplaceAll(feature+"_"+name, "-", "_")
	if opts.toolName != "" {
		tool = opts.toolName
	}
	queryInput := opts.method == "GET" || opts.method == "DELETE"
	inputValue := "input.Value"
	if kind == "http" && !queryInput {
		inputValue = "input.Body.Value"
	}
	var usecases []string
	for _, operation := range opts.operations {
		usecases = append(usecases, fmt.Sprintf("%q", operation))
	}
	capabilities := strings.Join(usecases, ",")
	declared, values, _ := arguments(opts.ports)
	hostParam, hostValue := "api huma.API", "api"
	if kind == "mcp" {
		hostParam, hostValue = "server *mcp.Server", "server"
	}
	var src strings.Builder
	fmt.Fprintf(&src, "package %s\nimport (\n\"context\"\ninbound %q\n", pkg, ports)
	if kind == "http" {
		src.WriteString("\"net/http\"\n\"github.com/danielgtaylor/huma/v2\"\n")
	} else {
		src.WriteString("\"github.com/modelcontextprotocol/go-sdk/mcp\"\n")
	}
	if projection != nil {
		projection.writeImports(&src)
	}
	src.WriteString(")\n")
	many := len(opts.ports) > 1
	outputField, outputType, tag := "Result", "string", "result"
	if many {
		outputField, outputType, tag = "Results", "[]string", "results"
	}
	resultShape := fmt.Sprintf("%s %s %cjson:%q%c", outputField, outputType, 96, tag, 96)
	if projection != nil {
		projection.writeDTOs(&src)
	} else if kind == "http" {
		if queryInput {
			fmt.Fprintf(&src, "type %sInput struct {Value string %cquery:\"value\" required:\"true\"%c}\n", action, 96, 96)
		} else {
			fmt.Fprintf(&src, "type %sInput struct {Body struct{ Value string %cjson:\"value\"%c }}\n", action, 96, 96)
		}
		fmt.Fprintf(&src, "type %sOutput struct {Body struct{%s}}\n", action, resultShape)
	} else {
		fmt.Fprintf(&src, "type %sInput struct {Value string %cjson:\"value\"%c}\n", action, 96, 96)
		fmt.Fprintf(&src, "type %sOutput struct {%s}\n", action, resultShape)
	}
	fmt.Fprintf(&src, "func Register%s(%s, %s) {\n", action, hostParam, declared)
	if opts.controller != "" {
		controller := opts.controller + "Controller"
		fmt.Fprintf(&src, "New%s(%s).Register%s(%s)\n}\n", controller, values, action, hostValue)
		fmt.Fprintf(&src, "func (c *%s) Register%s(%s) {\n", controller, action, hostParam)
	}
	if kind == "http" {
		fmt.Fprintf(&src, "huma.Register(api,huma.Operation{OperationID:%q,Method:http.Method%s,Path:%q,Metadata:map[string]any{\"groot.dev/operationId\":%q,\"groot.dev/uses\":[]string{%s}}},\n", tool, title(strings.ToLower(opts.method)), opts.path, "operation:"+feature+"/"+name, capabilities)
		fmt.Fprintf(&src, "func(ctx context.Context,input *%sInput)(*%sOutput,error){\n", action, action)
	} else {
		fmt.Fprintf(&src, "mcp.AddTool(server,&mcp.Tool{Name:%q,Description:%q,Meta:mcp.Meta{\"groot.dev/operationId\":%q,\"groot.dev/uses\":[]string{%s}}},\n", tool, "Run "+feature+" "+name, "operation:"+feature+"/"+name, capabilities)
		fmt.Fprintf(&src, "func(ctx context.Context,_ *mcp.CallToolRequest,input %sInput)(*mcp.CallToolResult,%sOutput,error){\n", action, action)
	}
	if projection != nil {
		port := transportArgument(0)
		if opts.controller != "" {
			port = "c." + opts.controllerFields[0]
		}
		projection.writeInvocation(&src, port)
		src.WriteString("})\n}\n")
		return src.String()
	}
	var names []string
	for index := range opts.ports {
		port := transportArgument(index)
		if opts.controller != "" {
			port = "c." + opts.controllerFields[index]
		}
		result := fmt.Sprintf("value%d", index+1)
		names = append(names, result)
		switch {
		case kind == "http":
			fmt.Fprintf(&src, "%s,err:=%s.Execute(ctx,%s)\nif err!=nil{return nil,huma.Error500InternalServerError(\"Internal error\")}\n", result, port, inputValue)
		default:
			fmt.Fprintf(&src, "%s,err:=%s.Execute(ctx,input.Value)\nif err!=nil{return nil,%sOutput{},err}\n", result, port, action)
		}
	}
	value := names[0]
	if many {
		value = "[]string{" + strings.Join(names, ",") + "}"
	}
	if kind == "http" {
		fmt.Fprintf(&src, "output:=new(%sOutput)\noutput.Body.%s=%s\nreturn output,nil\n", action, outputField, value)
	} else {
		fmt.Fprintf(&src, "return nil,%sOutput{%s:%s},nil\n", action, outputField, value)
	}
	src.WriteString("})\n}\n")
	return src.String()
}
