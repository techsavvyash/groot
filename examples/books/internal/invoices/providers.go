//go:build wireinject

package invoices

import (
	"github.com/goforj/wire"
	"github.com/techsavvyash/groot/examples/books/internal/invoices/adapters/outbound/memory"
	"github.com/techsavvyash/groot/examples/books/internal/invoices/app"
	"github.com/techsavvyash/groot/examples/books/internal/invoices/ports/inbound"
	"github.com/techsavvyash/groot/examples/books/internal/invoices/ports/outbound"
)

var Providers = wire.NewSet(
	memory.NewPlans,
	wire.Bind(new(outbound.PlanStore), new(*memory.Plans)),
	app.NewPreview,
	wire.Bind(new(inbound.Previewer), new(*app.Preview)),
	app.NewPlans,
	wire.Bind(new(inbound.PlanLister), new(*app.Plans)),
	wire.Bind(new(inbound.PlanSplitter), new(*app.Plans)),
)
