package invoices

import (
	"github.com/techsavvyash/groot/examples/books/internal/invoices/domain"
	"github.com/techsavvyash/groot/examples/books/internal/invoices/ports/inbound"
	"github.com/techsavvyash/groot/runtimes/go/fault"
)

var Catalog = fault.Catalog{
	fault.Define(domain.ErrInvalidLine, "invoices.invalid_line", fault.Invalid, "Invalid quantity or unit price"),
	fault.Define(inbound.ErrPlan, "invoices.plan_unavailable", fault.Invalid, "Payment plan unavailable"),
	fault.Define(inbound.ErrStore, "invoices.plan_store_unavailable", fault.Unavailable, "Payment plans temporarily unavailable"),
}
