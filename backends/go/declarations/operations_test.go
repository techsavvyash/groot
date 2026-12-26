package declarations

import "testing"

func TestAliasOperationFollowsProviderPrimaryInboundPort(t *testing.T) {
	const modulePath = "example.com/app/internal/shipping"
	const inbound = modulePath + "/ports/inbound"
	module := Module{Name: "shipping", Path: modulePath, Providers: []Provider{
		{Concrete: "Quote", Ports: []Port{{"Preview", inbound}, {"Quote", inbound}}},
		{Concrete: "NativeAdapter", Ports: []Port{{"Tax", inbound}, {"TaxPreview", inbound}}},
	}}
	for input, want := range map[string]string{
		"Quote": "operation:shipping/quote", "Preview": "operation:shipping/quote",
		"TaxPreview": "operation:shipping/tax", "Unbound": "",
	} {
		if got := InboundOperation(module, input); got != want {
			t.Errorf("operation for %s = %q, want %q", input, got, want)
		}
	}
}
