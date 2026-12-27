package scaffold

import (
	"errors"
	"fmt"
	"go/ast"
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
	controller, method, path, toolName string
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
	ports, operations, echo, err := g.verifyInboundPorts(feature, opts.ports)
	if err != nil {
		return nil, err
	}
	for _, operation := range operations {
		if operation != declarations.OperationID(feature, name) && !slices.Contains(opts.operations, operation) {
			opts.operations = append(opts.operations, operation)
		}
	}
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
	files := []source{{name + ".go", nativeTransport(kind, feature, name, pkg, ports, opts, echo)}}
	if opts.controller != "" {
		controllerFile := "controller_" + strings.ToLower(opts.controller) + ".go"
		original, err := filetree.Read(g.root, filepath.Join(dir, controllerFile))
		if err != nil {
			return nil, err
		}
		if original.Exists() {
			if err := checkController(original.Data, ports, opts); err != nil {
				return nil, fmt.Errorf("%s: %w", controllerFile, err)
			}
		} else {
			if err := g.noType(dir, opts.controller+"Controller"); err != nil {
				return nil, err
			}
			files = append(files, source{controllerFile, nativeController(pkg, ports, opts)})
		}
	}
	changes, err := g.createFiles(dir, files)
	if err != nil {
		return nil, err
	}
	return g.transportChanges(feature, kind, g.featurePath(feature)+"adapters/inbound/"+host, "Register"+title(name), changes)
}

func (g generation) verifyInboundPorts(feature string, names []string) (string, []string, bool, error) {
	path := g.featurePath(feature) + "ports/inbound"
	modules, err := declarations.Read(g.dir)
	if err != nil {
		return "", nil, false, err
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
		return "", nil, false, err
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
			return "", nil, false, fmt.Errorf("no declared provider for inbound port %s; generate or bind its service first", name)
		}
	}
	packages, err := gosource.Load(g.dir, path)
	if err != nil {
		return "", nil, false, err
	}
	pkg := packages[0]
	if len(pkg.Errors) != 0 {
		return "", nil, false, fmt.Errorf("load inbound ports: %s", pkg.Errors[0])
	}
	if err := gosource.Ready(pkg); err != nil {
		return "", nil, false, err
	}
	echo := true
	for _, name := range names {
		object := pkg.Types.Scope().Lookup(name)
		if object == nil || !types.IsInterface(object.Type()) {
			return "", nil, false, fmt.Errorf("inbound port %s is not a named interface", name)
		}
		method := types.NewMethodSet(object.Type()).Lookup(nil, "Execute")
		if method == nil {
			echo = false
			continue
		}
		sig := method.Obj().Type().(*types.Signature)
		echo = echo && sig.Params().Len() == 2 && sig.Results().Len() == 2 && !sig.Variadic() &&
			sig.Params().At(0).Type().String() == "context.Context" && types.Identical(sig.Params().At(1).Type(), types.Typ[types.String]) &&
			types.Identical(sig.Results().At(0).Type(), types.Typ[types.String]) && types.Identical(sig.Results().At(1).Type(), types.Universe.Lookup("error").Type())
	}
	operations := make([]string, 0, len(names))
	for _, name := range names {
		operation := declarations.InboundOperation(module, name)
		if operation == "" {
			operation = declarations.OperationID(feature, name)
		}
		operations = append(operations, operation)
	}
	return path, operations, echo, nil
}

func arguments(ports []string) (declared, values, fields string) {
	var d, v, f []string
	for index, port := range ports {
		arg := fmt.Sprintf("port%d", index+1)
		d = append(d, arg+" inbound."+port)
		v = append(v, arg)
		f = append(f, arg+" inbound."+port)
	}
	return strings.Join(d, ", "), strings.Join(v, ", "), strings.Join(f, "\n")
}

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

func checkController(source []byte, path string, opts transportOptions) error {
	_, file, err := parseSource(source)
	if err != nil {
		return err
	}
	name := opts.controller + "Controller"
	aliases := declaredImports(file)
	for _, decl := range file.Decls {
		function, ok := decl.(*ast.FuncDecl)
		if !ok || function.Recv != nil || function.Name.Name != "New"+name {
			continue
		}
		fields := function.Type.Params.List
		if len(fields) != len(opts.ports) {
			break
		}
		for index, field := range fields {
			selector, ok := field.Type.(*ast.SelectorExpr)
			if !ok || selector.Sel.Name != opts.ports[index] {
				return errors.New("controller already exists with different inbound ports")
			}
			id, ok := selector.X.(*ast.Ident)
			if !ok || id.Name != aliases[path] {
				return errors.New("controller already exists with different inbound ports")
			}
		}
		return nil
	}
	return errors.New("controller constructor does not match the requested inbound ports")
}

func nativeTransport(kind, feature, name, pkg, ports string, opts transportOptions, echo bool) string {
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
		if !echo {
			src.WriteString("\"errors\"\n")
		}
	}
	src.WriteString(")\n")
	many := len(opts.ports) > 1
	outputField, outputType, tag := "Result", "string", "result"
	if many {
		outputField, outputType, tag = "Results", "[]string", "results"
	}
	resultShape := fmt.Sprintf("%s %s %cjson:%q%c", outputField, outputType, 96, tag, 96)
	if kind == "http" {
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
	var names []string
	for index := range opts.ports {
		port := fmt.Sprintf("port%d", index+1)
		if opts.controller != "" {
			port = "c." + port
		}
		result := fmt.Sprintf("value%d", index+1)
		names = append(names, result)
		switch {
		case !echo:
			fmt.Fprintf(&src, "_=%s\n", port)
		case kind == "http":
			fmt.Fprintf(&src, "%s,err:=%s.Execute(ctx,%s)\nif err!=nil{return nil,huma.Error500InternalServerError(\"Internal error\")}\n", result, port, inputValue)
		default:
			fmt.Fprintf(&src, "%s,err:=%s.Execute(ctx,input.Value)\nif err!=nil{return nil,%sOutput{},err}\n", result, port, action)
		}
	}
	if !echo {
		if kind == "http" {
			src.WriteString("return nil,huma.NewError(501,\"Implement the selected inbound port calls\")\n")
		} else {
			fmt.Fprintf(&src, "return nil,%sOutput{},errors.New(\"implement the selected inbound port calls\")\n", action)
		}
	} else {
		value := names[0]
		if many {
			value = "[]string{" + strings.Join(names, ",") + "}"
		}
		if kind == "http" {
			fmt.Fprintf(&src, "output:=new(%sOutput)\noutput.Body.%s=%s\nreturn output,nil\n", action, outputField, value)
		} else {
			fmt.Fprintf(&src, "return nil,%sOutput{%s:%s},nil\n", action, outputField, value)
		}
	}
	src.WriteString("})\n}\n")
	return src.String()
}
