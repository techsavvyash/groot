package feature

import (
	"example.com/books-go/internal/invoices/app"
	"example.com/books-go/internal/invoices/ports/inbound"
	groot "github.com/techsavvyash/groot/runtimes/go"
)

var Services = groot.Services(
	groot.Provide(app.NewPreview).As(groot.Port[inbound.Preview]()),
	groot.Provide(app.NewPlans).As(groot.Port[inbound.PlanLister](), groot.Port[inbound.PlanSplitter]()),
)
