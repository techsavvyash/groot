package feature

import (
	"example.com/books-go/internal/invoices/domain"
	"example.com/books-go/internal/invoices/ports/inbound"
	"github.com/techsavvyash/groot/runtimes/go/fault"
)

// Catalog is the module's public failure contract.
var Catalog = fault.Catalog{
	fault.Define(domain.ErrInvalidLine, "invoices.invalid_line", fault.Invalid, "Invalid quantity or unit price"),
	fault.Define(inbound.ErrPlanUnavailable, "invoices.plan_unavailable", fault.Invalid, "Payment plan unavailable"),
	fault.Define(inbound.ErrPlanStoreUnavailable, "invoices.plan_store_unavailable", fault.Unavailable, "Payment plans temporarily unavailable"),
}
