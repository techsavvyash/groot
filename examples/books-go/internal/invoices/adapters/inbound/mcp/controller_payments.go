package mcptools

import "example.com/books-go/internal/invoices/ports/inbound"

type PaymentsController struct {
	preview inbound.Preview
	plans   inbound.PlanSplitter
}

func NewPaymentsController(preview inbound.Preview, plans inbound.PlanSplitter) *PaymentsController {
	return &PaymentsController{preview: preview, plans: plans}
}
