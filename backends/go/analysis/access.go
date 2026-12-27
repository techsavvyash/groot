package check

import (
	"go/ast"
	"go/constant"
	"go/token"
	"go/types"
	"path/filepath"
	"regexp"
	"slices"
	"strings"

	"github.com/techsavvyash/groot/backends/go/declarations"
	"golang.org/x/tools/go/packages"
	"golang.org/x/tools/go/types/typeutil"
)

const canonicalOperation = "groot.dev/operationId"
const accessUses = "groot.dev/uses"

var accessOperation = regexp.MustCompile(`^operation:[A-Za-z0-9_-]+(/[A-Za-z0-9_.-]+)+$`)

// AccessRequirements attributes mounts (including forwarded controller mounts)
// to the inbound ports declared on the registration's native entry point.
func AccessRequirements(pkgs []*packages.Package, modules []declarations.Module) map[*ast.CallExpr][]string {
	required := map[*ast.CallExpr][]string{}
	for _, module := range modules {
		for _, register := range module.Registrations {
			var uses []string
			for _, input := range register.Inputs {
				if strings.HasPrefix(input, "@") {
					continue
				}
				operation := declarations.InboundOperation(module, input)
				if operation == "" {
					operation = "<unresolved inbound port " + input + ">"
				}
				uses = append(uses, operation)
			}
			for mount := range declarations.ReachableCalls(pkgs, []declarations.Module{{Registrations: []declarations.Registration{register}}}) {
				required[mount] = append(required[mount], uses...)
			}
		}
	}
	return required
}

// RegistrationAccess identifies the exact operation IDs enforced by a mount.
func RegistrationAccess(root string, p *packages.Package, call *ast.CallExpr, required []string) ([]string, *Diagnostic) {
	desc, field, isRegistration := protectedDescriptor(p.TypesInfo, call)
	if !isRegistration {
		return nil, nil
	}
	position := p.Fset.PositionFor(call.Pos(), false)
	file, err := filepath.Rel(root, position.Filename)
	if err != nil {
		file = position.Filename
	}
	report := func(problem string) *Diagnostic {
		return &Diagnostic{
			Rule: "GRT305", File: filepath.ToSlash(file), Line: position.Line, Column: position.Column,
			Chain:       []string{"protected transport registration", problem},
			Remediation: "Use inline registration metadata with the canonical operation ID and list each composed service operation in groot.dev/uses.",
		}
	}
	literal := accessLiteral(desc)
	if literal == nil {
		return nil, report("cannot resolve the protected registration descriptor")
	}
	var metadataExpr ast.Expr
	for _, element := range literal.Elts {
		if pair, ok := element.(*ast.KeyValueExpr); ok {
			if name, ok := pair.Key.(*ast.Ident); ok && name.Name == field {
				metadataExpr = pair.Value
			}
		}
	}
	var operation string
	var uses []string
	if metadataExpr != nil {
		metadata := accessLiteral(metadataExpr)
		if metadata == nil {
			return nil, report("cannot resolve the " + field + " map")
		}
		for _, element := range metadata.Elts {
			pair, ok := element.(*ast.KeyValueExpr)
			if !ok {
				return nil, report("cannot resolve the " + field + " map")
			}
			key := p.TypesInfo.Types[pair.Key].Value
			if key == nil || key.Kind() != constant.String {
				return nil, report("cannot resolve a key in the " + field + " map")
			}
			switch constant.StringVal(key) {
			case canonicalOperation:
				operation = stringValue(p.TypesInfo, pair.Value)
				if !validAccessOperation(operation) || !accessStringType(p.TypesInfo.TypeOf(pair.Value)) {
					return nil, report("cannot resolve " + canonicalOperation)
				}
			case accessUses:
				list := accessLiteral(pair.Value)
				if list == nil || !accessListType(p.TypesInfo.TypeOf(pair.Value)) {
					return nil, report("cannot resolve " + accessUses + " as an inline string list")
				}
				for _, item := range list.Elts {
					id := stringValue(p.TypesInfo, item)
					if !validAccessOperation(id) || !accessStringType(p.TypesInfo.TypeOf(item)) {
						return nil, report("cannot resolve a canonical operation in " + accessUses)
					}
					uses = append(uses, id)
				}
			}
		}
	}
	if operation == "" {
		return nil, report("missing " + canonicalOperation)
	}
	missing := []string{}
	for _, id := range required {
		if id != operation && !slices.Contains(uses, id) {
			missing = append(missing, id)
		}
	}
	if len(missing) != 0 {
		slices.Sort(missing)
		return nil, report("missing " + accessUses + ": " + strings.Join(slices.Compact(missing), ", "))
	}
	return append([]string{operation}, uses...), nil
}

func protectedDescriptor(info *types.Info, call *ast.CallExpr) (ast.Expr, string, bool) {
	fn := typeutil.StaticCallee(info, call)
	if fn == nil || fn.Pkg() == nil || len(call.Args) < 2 {
		return nil, "", false
	}
	switch fn.Pkg().Path() {
	case mcpPath:
		if fn.Name() == "AddTool" {
			index := 1
			if fn.Signature().Recv() != nil {
				index = 0
				if selector, ok := ast.Unparen(call.Fun).(*ast.SelectorExpr); ok {
					if selection := info.Selections[selector]; selection != nil && selection.Kind() == types.MethodExpr {
						index = 1
					}
				}
			}
			return call.Args[index], "Meta", true
		}
	case humaPath:
		switch fn.Name() {
		case "Register":
			return call.Args[1], "Metadata", true
		case "Get", "Head", "Put", "Post", "Patch", "Delete", "Options", "Trace", "Connect":
			return nil, "Metadata", true
		}
	}
	return nil, "", false
}

func accessLiteral(expr ast.Expr) *ast.CompositeLit {
	expr = ast.Unparen(expr)
	if pointer, ok := expr.(*ast.UnaryExpr); ok && pointer.Op == token.AND {
		expr = ast.Unparen(pointer.X)
	}
	literal, _ := expr.(*ast.CompositeLit)
	return literal
}

func accessListType(t types.Type) bool {
	return t != nil && (types.Identical(t, types.NewSlice(types.Typ[types.String])) ||
		types.Identical(t, types.NewSlice(types.Universe.Lookup("any").Type())))
}

func validAccessOperation(id string) bool {
	return len(id) <= 160 && accessOperation.MatchString(id)
}

func accessStringType(t types.Type) bool {
	return t != nil && (types.Identical(t, types.Typ[types.String]) || types.Identical(t, types.Typ[types.UntypedString]))
}
