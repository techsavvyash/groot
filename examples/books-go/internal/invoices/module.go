package feature

import (
	"example.com/books-go/internal/invoices/adapters/inbound/httpapi"
	mcptools "example.com/books-go/internal/invoices/adapters/inbound/mcp"
	groot "github.com/techsavvyash/groot/runtimes/go"
)

var Module = groot.Module{
	Name:     "invoices",
	Services: Services,
	Families: []groot.ProviderFamily{grootCatalogFamily},
	HTTP: groot.HTTP(
		httpapi.RegisterPreview,
		httpapi.RegisterListPlans,
	),
	MCP: groot.MCP(mcptools.RegisterPreviewPlan),
}
