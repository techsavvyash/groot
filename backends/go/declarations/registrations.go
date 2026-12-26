package declarations

import (
	"go/ast"
	"go/token"
	"go/types"
	"strings"
)

const (
	humaPath = "github.com/danielgtaylor/huma/v2"
	mcpPath  = "github.com/modelcontextprotocol/go-sdk/mcp"
)

// Registration is an explicit native transport callback in a module.
type Registration struct {
	Host, Package, Function string
	Inputs                  []string
	Source                  token.Position
}

func (r reader) transportRegistrations(module Module, host string, expr ast.Expr) ([]Registration, error) {
	groupName := strings.ToUpper(host)
	call, err := r.call(expr, groupName)
	if err != nil {
		return nil, err
	}
	var registrations []Registration
	for _, argument := range call.Args {
		var reference types.Object
		switch value := r.resolve(argument).(type) {
		case *ast.Ident:
			reference = r.TypesInfo.Uses[value]
		case *ast.SelectorExpr:
			reference = r.TypesInfo.Uses[value.Sel]
		}
		function, ok := reference.(*types.Func)
		if !ok || function.Pkg() == nil || !function.Exported() || function.Signature().Recv() != nil {
			return nil, r.fail(argument, "register an exported native callback function")
		}
		pkg := function.Pkg().Path()
		if !strings.HasPrefix(pkg, module.Path+"/adapters/inbound/") {
			return nil, r.fail(argument, "registration must belong to the module's inbound adapters")
		}
		sig := function.Signature()
		if sig.Results().Len() != 0 || sig.Variadic() || sig.TypeParams().Len() != 0 || sig.Params().Len() == 0 || !registeredHost(sig.Params().At(0).Type(), host) {
			return nil, r.fail(argument, "registration must accept its native host first and return no results")
		}
		id := pkg + "." + function.Name()
		if err := r.unique(argument, "registration", id); err != nil {
			return nil, err
		}
		rx := Registration{Host: host, Package: pkg, Function: function.Name(), Source: r.pos(argument)}
		for index := 1; index < sig.Params().Len(); index++ {
			param := sig.Params().At(index)
			named, ok := types.Unalias(param.Type()).(*types.Named)
			if !ok || named.Obj().Pkg() == nil {
				return nil, r.fail(argument, "registration dependencies must be named inbound ports or configuration")
			}
			switch path := named.Obj().Pkg().Path(); {
			case path == module.Path+"/ports/inbound" && types.IsInterface(named):
				rx.Inputs = append(rx.Inputs, named.Obj().Name())
			case path == runtimePath && named.Obj().Name() == "Config":
				rx.Inputs = append(rx.Inputs, "@config")
			case path == runtimePath+"/config" && named.Obj().Name() == "Snapshot":
				rx.Inputs = append(rx.Inputs, "@settings")
			default:
				return nil, r.fail(argument, "registration dependencies must be the module's inbound ports or configuration")
			}
		}
		registrations = append(registrations, rx)
	}
	return registrations, nil
}

func registeredHost(t types.Type, host string) bool {
	t = types.Unalias(t)
	if host == "mcp" {
		ptr, ok := t.(*types.Pointer)
		if !ok {
			return false
		}
		t = types.Unalias(ptr.Elem())
	}
	named, ok := t.(*types.Named)
	if !ok || named.Obj().Pkg() == nil {
		return false
	}
	return host == "http" && named.Obj().Pkg().Path() == humaPath && named.Obj().Name() == "API" ||
		host == "mcp" && named.Obj().Pkg().Path() == mcpPath && named.Obj().Name() == "Server"
}
