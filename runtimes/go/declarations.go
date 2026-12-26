package groot

import (
	"reflect"

	"github.com/techsavvyash/groot/runtimes/go/config"
)

// Module is the static entry point for one feature. The compiler reads it
// from source. Evaluating the declaration never invokes a constructor.
type Module struct {
	Name     string
	Services []Provider
	Families []ProviderFamily
	Imports  []string
	Exports  []PortRef
	HTTP     []Registration
	MCP      []Registration
}

// Provider describes one constructor, even when it exposes several ports.
// Wire is responsible for construction and cleanup.
type Provider struct {
	constructor any
	ports       []PortRef
	name        string
	schema      *config.Schema
}

// PortRef records the declared interface without allocating an implementation.
type PortRef struct{ contract reflect.Type }

func Port[T any]() PortRef             { return PortRef{contract: reflect.TypeFor[T]()} }
func Provide(constructor any) Provider { return Provider{constructor: constructor} }
func (p Provider) As(ports ...PortRef) Provider {
	p.ports = append([]PortRef(nil), ports...)
	return p
}
func Services(providers ...Provider) []Provider { return append([]Provider(nil), providers...) }
