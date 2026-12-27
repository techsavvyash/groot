package declarations

import (
	"go/ast"
	"go/parser"
	"go/token"
	"go/types"
	"testing"
)

func TestInboundOperationKeepsIndependentContractsDistinct(t *testing.T) {
	const modulePath = "example.com/app/internal/shipping"
	const inbound = modulePath + "/ports/inbound"
	fset := token.NewFileSet()
	source, err := parser.ParseFile(fset, "ports.go", `package inbound
type Quote interface { Execute(string) string }
type Preview interface { Quote }
type SameShape interface { Execute(string) string }
type Extended interface { Quote; Other() }
type PaymentCreator interface { Create() }
type PaymentRefunder interface { Refund() }
`, 0)
	if err != nil {
		t.Fatal(err)
	}
	pkg, err := new(types.Config).Check(inbound, fset, []*ast.File{source}, nil)
	if err != nil {
		t.Fatal(err)
	}
	provider := func(concrete string, names ...string) Provider {
		result := Provider{Concrete: concrete}
		var contracts []*types.Named
		for _, name := range names {
			result.Ports = append(result.Ports, Port{Name: name, Package: inbound})
			contracts = append(contracts, pkg.Scope().Lookup(name).Type().(*types.Named))
		}
		result.OperationAliases = inboundAliases(result, contracts)
		return result
	}
	module := Module{Name: "shipping", Path: modulePath, Providers: []Provider{
		provider("Quote", "Preview", "SameShape", "Extended", "Quote"),
		provider("PaymentService", "PaymentCreator", "PaymentRefunder"),
	}}
	for input, want := range map[string]string{
		"Quote": "operation:shipping/quote", "Preview": "operation:shipping/quote",
		"SameShape": "operation:shipping/same-shape", "Extended": "operation:shipping/extended",
		"PaymentCreator": "operation:shipping/payment-creator", "PaymentRefunder": "operation:shipping/payment-refunder",
		"Unbound": "",
	} {
		if got := InboundOperation(module, input); got != want {
			t.Errorf("operation for %s = %q, want %q", input, got, want)
		}
	}
}
