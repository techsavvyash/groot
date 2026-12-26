package model

import (
	"go/ast"
	"go/types"
	"regexp"
	"slices"
	"strings"

	"github.com/techsavvyash/groot/runtimes/go/fault"
	"golang.org/x/tools/go/packages"
	"golang.org/x/tools/go/types/typeutil"
)

var faultCode = regexp.MustCompile(`^[a-z][a-z0-9_-]*(\.[a-z][a-z0-9_-]*)+$`)

type faultFact struct {
	id       string
	contract fault.PublicContract
}

func (r *reader) discoverFaults(pkg *packages.Package) {
	symbol := pkg.Types.Scope().Lookup("Catalog")
	if symbol == nil {
		return
	}
	named, ok := types.Unalias(symbol.Type()).(*types.Named)
	if !ok || named.Obj().Pkg() == nil || named.Obj().Pkg().Path() != goRuntime+"/fault" || named.Obj().Name() != "Catalog" {
		return
	}
	literal, ok := r.initializers[symbol].(*ast.CompositeLit)
	if !ok {
		r.incomplete["errors"] = true
		return
	}
	for _, expr := range literal.Elts {
		call, ok := ast.Unparen(expr).(*ast.CallExpr)
		if !ok || len(call.Args) != 4 {
			r.incomplete["errors"] = true
			continue
		}
		callee := typeutil.StaticCallee(pkg.TypesInfo, call)
		if callee == nil || callee.Pkg() == nil || callee.Pkg().Path() != goRuntime+"/fault" || callee.Name() != "Define" {
			r.incomplete["errors"] = true
			continue
		}
		code, category, message := literalString(pkg, call.Args[1]), literalString(pkg, call.Args[2]), literalString(pkg, call.Args[3])
		source := r.source(pkg, call.Pos())
		if !faultCode.MatchString(code) || message == "" || (category != "invalid" && category != "unavailable") {
			r.incomplete["errors"] = true
			r.diagnostic("GRT404", "warning", "fault entry requires a static code, kind and public message", "", source)
			continue
		}
		contract := fault.PublicContract{Code: code, Kind: fault.Kind(category), Message: message}
		outcome := "rejected"
		contract.Status = 400
		if category == "unavailable" {
			contract.Status = 503
			outcome = "failed"
		}
		id := "error:" + strings.ReplaceAll(code, ".", "/")
		entity := row{"id": id, "code": code, "category": category, "message": message, "status": contract.Status, "outcome": outcome, "evidence": "declared"}
		if category == "unavailable" {
			entity["retryable"] = true
		}
		setSource(entity, source)
		r.rows["errors"] = append(r.rows["errors"], entity)
		if symbol := symbolReference(pkg, call.Args[0]); symbol != nil {
			r.faults[symbol] = faultFact{id: id, contract: contract}
		}
	}
}

func symbolReference(pkg *packages.Package, expr ast.Expr) types.Object {
	switch ref := ast.Unparen(expr).(type) {
	case *ast.Ident:
		return pkg.TypesInfo.Uses[ref]
	case *ast.SelectorExpr:
		return pkg.TypesInfo.Uses[ref.Sel]
	default:
		return nil
	}
}

func (r *reader) operationFaults(pkg *packages.Package, transport string, registered registration, entity, operation row) {
	facts := make(map[string]faultFact)
	visited := make(map[*types.Func]bool)
	var discover func(*packages.Package, ast.Node)
	discover = func(owner *packages.Package, node ast.Node) {
		if node == nil {
			return
		}
		ast.Inspect(node, func(node ast.Node) bool {
			call, ok := node.(*ast.CallExpr)
			if !ok {
				return true
			}
			callee := typeutil.StaticCallee(owner.TypesInfo, call)
			if callee == nil || callee.Pkg() == nil {
				return true
			}
			adapter := "httpx"
			if transport == "mcp" {
				adapter = "mcpx"
			}
			if callee.Pkg().Path() == goRuntime+"/"+adapter && callee.Name() == "Public" {
				for _, arg := range call.Args[2:] {
					if fact, known := r.faults[symbolReference(owner, arg)]; known {
						facts[fact.id] = fact
					}
				}
			} else {
				r.visitCallable(callee, visited, discover)
			}
			return true
		})
	}
	if function, ok := symbolReference(pkg, registered.callback).(*types.Func); ok {
		r.visitCallable(function, visited, discover)
	}
	discover(pkg, registered.callback)
	if len(facts) == 0 {
		return
	}
	var ids []string
	for id := range facts {
		ids = append(ids, id)
	}
	slices.Sort(ids)
	entity["errorIds"] = ids
	combined, _ := operation["errorIds"].([]string)
	combined = append(slices.Clone(combined), ids...)
	slices.Sort(combined)
	operation["errorIds"] = slices.Compact(combined)
	contract := fault.OperationContract{Method: registered.method, OperationID: registered.explicitID}
	if transport == "http" {
		contract.Path, _ = registered.expression["value"].(string)
	} else {
		contract.Tool, _ = registered.expression["value"].(string)
	}
	for _, id := range ids {
		contract.Errors = append(contract.Errors, facts[id].contract)
	}
	r.errorContracts = append(r.errorContracts, contract)
}

func (r *reader) visitCallable(fn *types.Func, visited map[*types.Func]bool, discover func(*packages.Package, ast.Node)) {
	fn = fn.Origin()
	if visited[fn] || fn.Pkg() == nil {
		return
	}
	visited[fn] = true
	pkg := r.packages[fn.Pkg().Path()]
	if pkg == nil || !strings.Contains(pkg.PkgPath, "/adapters/inbound") {
		return
	}
	for _, file := range pkg.Syntax {
		for _, decl := range file.Decls {
			if native, ok := decl.(*ast.FuncDecl); ok && pkg.TypesInfo.Defs[native.Name] == fn {
				discover(pkg, native.Body)
				return
			}
		}
	}
}
