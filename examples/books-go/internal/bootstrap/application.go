package bootstrap

import groot "github.com/techsavvyash/groot/runtimes/go"

import moduleInvoices "example.com/books-go/internal/invoices"

// Application declares every module and the hosts available to this service.
var Application = groot.Application{
	Name: "books-go",
	Modules: groot.Modules(
		moduleInvoices.Module,
	),
	Transports: Transports,
}
