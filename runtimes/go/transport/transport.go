// Package transport defines the transport values used by an application entry point.
package transport

// Declaration identifies an available host independently of deployment profiles.
type Declaration struct{ kind string }

func HTTP() Declaration            { return Declaration{kind: "http"} }
func MCP() Declaration             { return Declaration{kind: "mcp"} }
func (d Declaration) Kind() string { return d.kind }
