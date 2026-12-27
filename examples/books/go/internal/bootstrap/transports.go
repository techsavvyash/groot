package bootstrap

import (
	groot "github.com/techsavvyash/groot/runtimes/go"
	httpx "github.com/techsavvyash/groot/runtimes/go/httpx"
	mcpx "github.com/techsavvyash/groot/runtimes/go/mcpx"
)

// Transports declares which native hosts the application supports.
var Transports = groot.Transports(httpx.Transport(), mcpx.Transport())
