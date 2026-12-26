// Package transport defines the transport values used by an application entry point.
package transport

import (
	"context"
	"net/http"
)

// Host mounts an operation on Groot's shared listener with its access policy.
type Host interface {
	Handle(pattern, operation string, handler http.Handler) error
}

// Lifecycle starts a transport resource and returns its cleanup.
type Lifecycle func(context.Context) (func(), error)

// Declaration identifies an available host independently of deployment profiles.
type Declaration struct {
	kind  string
	mount func(Host) error
	start Lifecycle
}

func HTTP() Declaration { return Declaration{kind: "http"} }
func MCP() Declaration  { return Declaration{kind: "mcp"} }

// Custom contributes a transport through native mount and lifecycle hooks.
func Custom(kind string, mount func(Host) error) Declaration {
	return Declaration{kind: kind, mount: mount}
}

func (d Declaration) WithLifecycle(start Lifecycle) Declaration {
	d.start = start
	return d
}

func (d Declaration) Kind() string { return d.kind }

func (d Declaration) Mount(host Host) error {
	if d.mount == nil {
		return nil
	}
	return d.mount(host)
}

func (d Declaration) Start(ctx context.Context) (func(), error) {
	if d.start == nil {
		return nil, nil
	}
	return d.start(ctx)
}
