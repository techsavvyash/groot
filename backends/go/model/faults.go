package model

import (
	"go/ast"
	"go/types"
	"slices"
	"strings"

	"github.com/techsavvyash/groot/backends/go/source"
	"github.com/techsavvyash/groot/runtimes/go/fault"
	"golang.org/x/tools/go/packages"
	"golang.org/x/tools/go/types/typeutil"
)

type faultFact struct {
	module   string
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
		r.contractFailure(r.source(pkg, symbol.Pos()), "declare the fault catalog as a static native literal")
		return
	}
	module, owner := featureOf(pkg.PkgPath)
	if module == "" || owner != pkg.PkgPath {
		return
	}
	for _, expr := range literal.Elts {
		call, ok := ast.Unparen(expr).(*ast.CallExpr)
		if !ok || len(call.Args) < 4 || len(call.Args) > 5 || call.Ellipsis.IsValid() {
			r.contractFailure(r.source(pkg, expr.Pos()), "use static fault.Define declarations in the catalog")
			continue
		}
		callee := typeutil.StaticCallee(pkg.TypesInfo, call)
		if callee == nil || callee.Pkg() == nil || callee.Pkg().Path() != goRuntime+"/fault" || callee.Name() != "Define" {
			r.contractFailure(r.source(pkg, call.Pos()), "use the native fault.Define declaration")
			continue
		}
		code, category, message := literalString(pkg, call.Args[1]), literalString(pkg, call.Args[2]), literalString(pkg, call.Args[3])
		position := r.source(pkg, call.Pos())
		details, validDetails := source.FaultDetails(pkg.TypesInfo, call.Args)
		sentinel := symbolReference(pkg, call.Args[0])
		if sentinel == nil || sentinel.Pkg() == nil || (sentinel.Pkg().Path() != owner && !strings.HasPrefix(sentinel.Pkg().Path(), owner+"/")) ||
			!strings.HasPrefix(code, module+".") ||
			!fault.ValidPublic(code, fault.Kind(category), message) || !validDetails {
			r.incomplete["errors"] = true
			r.contractFailure(position, "fault entry requires a module-owned code and sentinel, category, safe public message and static detail schema when declared")
			continue
		}
		kind := fault.Kind(category)
		contract := fault.PublicContract{Code: code, Kind: kind, Message: message, Status: kind.Status(), Details: details}
		outcome := "rejected"
		if kind == fault.Unavailable {
			outcome = "failed"
		}
		id := "error:" + strings.ReplaceAll(code, ".", "/")
		if _, exists := r.faults[sentinel]; exists || slices.ContainsFunc(r.rows["errors"], func(entry row) bool { return entry["id"] == id }) {
			r.contractFailure(position, "duplicate public fault code or sentinel")
			continue
		}
		entity := row{"id": id, "moduleId": "module:" + module, "code": code, "category": category, "message": message, "status": contract.Status, "outcome": outcome, "evidence": "declared"}
		if kind == fault.Unavailable {
			entity["retryable"] = true
		}
		if len(details) > 0 {
			entity["details"] = details
		}
		setSource(entity, position)
		r.rows["errors"] = append(r.rows["errors"], entity)
		r.faults[sentinel] = faultFact{module: module, id: id, contract: contract}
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
				seen := make(map[string]bool)
				for _, arg := range call.Args[2:] {
					fact, known := r.faults[symbolReference(owner, arg)]
					module, _ := featureOf(pkg.PkgPath)
					if !known || fact.module != module || seen[fact.id] {
						r.contractFailure(r.source(owner, arg.Pos()), "operation declares an unknown, nonlocal or duplicate public fault")
						continue
					}
					seen[fact.id] = true
					facts[fact.id] = fact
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
		if contract.Tool == "" {
			module, _ := featureOf(pkg.PkgPath)
			contract.ToolOperationID, _ = r.registrationIdentity(pkg, module, transport, registered)
			if contract.ToolOperationID == "" {
				source, _ := entity["source"].(row)
				r.contractFailure(source, "symbolic MCP fault contracts require an explicit operation identity")
				return
			}
		}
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
