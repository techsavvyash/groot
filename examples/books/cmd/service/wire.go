//go:build wireinject

package main

import (
	"github.com/goforj/wire"
	"github.com/techsavvyash/groot/runtimes/go"
	"github.com/techsavvyash/groot/examples/books/internal/invoices"
	"github.com/techsavvyash/groot/examples/books/internal/invoices/adapters/inbound/httpapi"
	mcptools "github.com/techsavvyash/groot/examples/books/internal/invoices/adapters/inbound/mcp"
)

func buildApp(cfg groot.Config) (*groot.Runtime, func(), error) {
	wire.Build(invoices.Providers, httpapi.NewHandler, mcptools.NewHandler, register)
	return nil, nil, nil
}
