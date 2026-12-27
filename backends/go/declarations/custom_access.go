package declarations

import (
	"go/ast"
	"go/constant"
	"go/token"
	"go/types"
	"net/http"
	"regexp"
	"strings"

	"github.com/techsavvyash/groot/runtimes/go/transport"
)

var customOperationID = regexp.MustCompile(`^operation:[A-Za-z0-9_-]+(/[A-Za-z0-9_.-]+)+$`)

func (r configReader) customAccessOperations(mounts []ast.Expr) ([]string, error) {
	var operations []string
	mux := http.NewServeMux()
	for _, mount := range mounts {
		body, host := r.customMountBody(mount)
		if body == nil || host == nil {
			return nil, r.fail(mount, "custom access requires a static mount function declared in the bootstrap package")
		}
		count := 0
		for i, statement := range body.List {
			var call *ast.CallExpr
			switch statement := statement.(type) {
			case *ast.ReturnStmt:
				if i == len(body.List)-1 && len(statement.Results) == 1 {
					if r.isNil(statement.Results[0]) {
						continue
					}
					call, _ = ast.Unparen(statement.Results[0]).(*ast.CallExpr)
				}
			case *ast.IfStmt:
				call = r.customMountErrorCheck(statement)
			}
			if call == nil {
				return nil, r.fail(statement, "custom access requires direct host.Handle calls with registration errors returned")
			}
			operation, err := r.customHandle(mux, call, host)
			if err != nil {
				return nil, err
			}
			count++
			operations = append(operations, operation)
		}
		if count == 0 {
			return nil, r.fail(mount, "custom access requires at least one static host.Handle registration")
		}
	}
	return operations, nil
}

func (r configReader) customMountBody(mount ast.Expr) (*ast.BlockStmt, *types.Var) {
	switch value := ast.Unparen(mount).(type) {
	case *ast.FuncLit:
		signature := r.TypesInfo.TypeOf(value).(*types.Signature)
		return value.Body, signature.Params().At(0)
	case *ast.Ident:
		function, ok := r.TypesInfo.Uses[value].(*types.Func)
		if !ok || function.Pkg() != r.Types {
			return nil, nil
		}
		for _, file := range r.Syntax {
			for _, declaration := range file.Decls {
				if fn, ok := declaration.(*ast.FuncDecl); ok && r.TypesInfo.Defs[fn.Name] == function {
					return fn.Body, function.Signature().Params().At(0)
				}
			}
		}
	}
	return nil, nil
}

// Recognize the usual early return for an unsuccessful route registration.
func (r configReader) customMountErrorCheck(statement *ast.IfStmt) *ast.CallExpr {
	assignment, ok := statement.Init.(*ast.AssignStmt)
	if !ok || assignment.Tok != token.DEFINE || len(assignment.Lhs) != 1 || len(assignment.Rhs) != 1 ||
		statement.Else != nil || len(statement.Body.List) != 1 {
		return nil
	}
	binding, ok := assignment.Lhs[0].(*ast.Ident)
	if !ok || binding.Name == "_" {
		return nil
	}
	call, _ := ast.Unparen(assignment.Rhs[0]).(*ast.CallExpr)
	condition, ok := ast.Unparen(statement.Cond).(*ast.BinaryExpr)
	if !ok || condition.Op != token.NEQ {
		return nil
	}
	reference, ok := ast.Unparen(condition.X).(*ast.Ident)
	symbol := r.TypesInfo.Defs[binding]
	if !ok || r.TypesInfo.Uses[reference] != symbol || !r.isNil(condition.Y) {
		return nil
	}
	returned, ok := statement.Body.List[0].(*ast.ReturnStmt)
	if !ok || len(returned.Results) != 1 {
		return nil
	}
	failure, ok := ast.Unparen(returned.Results[0]).(*ast.Ident)
	if !ok || r.TypesInfo.Uses[failure] != symbol {
		return nil
	}
	return call
}

func (r configReader) isNil(expression ast.Expr) bool {
	identifier, ok := ast.Unparen(expression).(*ast.Ident)
	return ok && r.TypesInfo.Uses[identifier] == types.Universe.Lookup("nil")
}

func (r configReader) customHandle(mux *http.ServeMux, call *ast.CallExpr, host *types.Var) (string, error) {
	method, ok := ast.Unparen(call.Fun).(*ast.SelectorExpr)
	if !ok || len(call.Args) != 3 {
		return "", r.fail(call, "custom access requires a direct host.Handle registration")
	}
	receiver, ok := ast.Unparen(method.X).(*ast.Ident)
	selection := r.TypesInfo.Selections[method]
	if !ok || r.TypesInfo.Uses[receiver] != host || selection == nil || selection.Kind() != types.MethodVal ||
		selection.Obj().Name() != "Handle" || selection.Obj().Pkg().Path() != runtimePath+"/transport" {
		return "", r.fail(call, "custom access requires a direct host.Handle registration")
	}
	pattern := r.customAccessString(call.Args[0])
	if pattern == "" {
		return "", r.fail(call.Args[0], "custom access requires a static route pattern")
	}
	operation := r.customAccessString(call.Args[1])
	if len(operation) > 160 || !customOperationID.MatchString(operation) {
		return "", r.fail(call.Args[1], "custom access requires a canonical operation ID")
	}
	handler := call.Args[2]
	if r.isNil(handler) {
		return "", r.fail(handler, "custom access requires a route handler")
	}
	for node := range ast.Preorder(handler) {
		if identifier, ok := node.(*ast.Ident); ok && r.TypesInfo.Uses[identifier] == host {
			return "", r.fail(identifier, "custom access cannot pass the mount host to a handler")
		}
	}
	if !validCustomPattern(mux, pattern) {
		return "", r.fail(call.Args[0], "invalid, reserved or conflicting custom route pattern")
	}
	return operation, nil
}

func (r configReader) customAccessString(expression ast.Expr) string {
	value := r.TypesInfo.Types[expression].Value
	if value == nil || value.Kind() != constant.String {
		return ""
	}
	return constant.StringVal(value)
}

func validCustomPattern(mux *http.ServeMux, pattern string) (valid bool) {
	address := pattern
	if _, route, found := strings.Cut(address, " "); found {
		address = strings.TrimSpace(route)
	}
	if !strings.HasPrefix(address, "/") {
		if _, route, found := strings.Cut(address, "/"); found {
			address = "/" + route
		}
	}
	if transport.ReservedPath(address) {
		return false
	}
	defer func() {
		if recover() != nil {
			valid = false
		}
	}()
	mux.Handle(pattern, http.NotFoundHandler())
	return true
}
