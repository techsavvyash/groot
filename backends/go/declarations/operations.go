package declarations

import "strings"

// InboundOperation identifies the service operation supplied by an inbound
// port. An alias shares the operation of its provider's primary inbound port.
// Prefer the port named for the concrete service, or use the first declared
// inbound port when a native provider uses a different naming convention.
func InboundOperation(module Module, portName string) string {
	for _, provider := range module.Providers {
		var primary string
		var suppliesPort bool
		for _, port := range provider.Ports {
			if port.Package != module.Path+"/ports/inbound" {
				continue
			}
			suppliesPort = suppliesPort || port.Name == portName
			if primary == "" || port.Name == provider.Concrete {
				primary = port.Name
			}
		}
		if suppliesPort {
			return OperationID(module.Name, primary)
		}
	}
	return ""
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
