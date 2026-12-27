package httpapi

import "example.com/books/internal/invoices/ports/inbound"

type InvoicesController struct {
	preview inbound.Preview
}

func NewInvoicesController(preview inbound.Preview) *InvoicesController {
	return &InvoicesController{preview: preview}
}
