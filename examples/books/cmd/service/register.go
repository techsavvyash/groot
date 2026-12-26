package main

import (
	"github.com/techsavvyash/groot/runtimes/go"
	"github.com/techsavvyash/groot/examples/books/internal/invoices"
	"github.com/techsavvyash/groot/examples/books/internal/invoices/adapters/inbound/httpapi"
	mcptools "github.com/techsavvyash/groot/examples/books/internal/invoices/adapters/inbound/mcp"
	"github.com/techsavvyash/groot/examples/books/internal/invoices/ports/inbound"
)

func register(cfg groot.Config, preview *httpapi.Handler, plans inbound.PlanLister, tools *mcptools.Handler) (*groot.Runtime, error) {
	if cfg.Name == "" {
		cfg.Name = "Books Preview"
	}
	rt, err := groot.New(cfg, invoices.Catalog)
	if err != nil {
		return nil, err
	}
	preview.Register(rt.HTTP)
	httpapi.RegisterPlans(rt.HTTP, plans)
	tools.Register(rt.MCP)
	return rt, nil
}
