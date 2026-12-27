package source

import (
	"go/ast"
	"go/constant"
	"go/types"

	"github.com/techsavvyash/groot/runtimes/go/fault"
)

// FaultDetails reads the optional static detail schema of a fault.Define call.
func FaultDetails(info *types.Info, args []ast.Expr) (fault.Details, bool) {
	if len(args) == 4 {
		return nil, true
	}
	if len(args) != 5 {
		return nil, false
	}
	literal, ok := ast.Unparen(args[4]).(*ast.CompositeLit)
	if !ok {
		return nil, false
	}
	details := make(fault.Details, len(literal.Elts))
	for _, element := range literal.Elts {
		field, ok := element.(*ast.KeyValueExpr)
		if !ok {
			return nil, false
		}
		key, value := detailString(info, field.Key), detailString(info, field.Value)
		if _, exists := details[key]; exists {
			return nil, false
		}
		details[key] = value
	}
	return details, fault.ValidDetails(details)
}

func detailString(info *types.Info, expr ast.Expr) string {
	value := info.Types[expr].Value
	if value != nil && value.Kind() == constant.String {
		return constant.StringVal(value)
	}
	return ""
}
