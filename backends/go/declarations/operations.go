package declarations

import (
	"go/types"
	"strings"
)

// InboundOperation keeps independent inbound contracts distinct even when
// they share one implementation. Only explicitly embedded equivalent ports
// share the operation of the concrete-named primary.
func InboundOperation(module Module, portName string) string {
	for _, provider := range module.Providers {
		for _, port := range provider.Ports {
			if port.Name == portName && port.Package == module.Path+"/ports/inbound" {
				if primary := provider.OperationAliases[port.Name]; primary != "" {
					return OperationID(module.Name, primary)
				}
				return OperationID(module.Name, port.Name)
			}
		}
	}
	return ""
}

func inboundAliases(provider Provider, contracts []*types.Named) map[string]string {
	var primary *types.Named
	for i, port := range provider.Ports {
		if port.Name == provider.Concrete && strings.HasSuffix(port.Package, "/ports/inbound") {
			primary = contracts[i]
			break
		}
	}
	if primary == nil {
		return nil
	}
	var aliases map[string]string
	for i, port := range provider.Ports {
		if port.Name == provider.Concrete || port.Package != primary.Obj().Pkg().Path() {
			continue
		}
		contract := contracts[i].Underlying().(*types.Interface)
		if !types.Identical(contract, primary.Underlying()) {
			continue
		}
		for embedded := range contract.NumEmbeddeds() {
			if types.Identical(types.Unalias(contract.EmbeddedType(embedded)), primary) {
				if aliases == nil {
					aliases = make(map[string]string)
				}
				aliases[port.Name] = provider.Concrete
				break
			}
		}
	}
	return aliases
}

func OperationID(feature, name string) string {
	var slug strings.Builder
	for i, character := range name {
		if character >= 'A' && character <= 'Z' {
			if i > 0 {
				slug.WriteByte('-')
			}
			character += 'a' - 'A'
		}
		slug.WriteRune(character)
	}
	return "operation:" + feature + "/" + slug.String()
}
