package mcptools

import (
	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/techsavvyash/groot/examples/books/internal/invoices/ports/inbound"
)

type Handler struct {
	preview inbound.Previewer
	plans   inbound.PlanSplitter
}

func NewHandler(p inbound.Previewer, s inbound.PlanSplitter) *Handler { return &Handler{p, s} }

func (h *Handler) Register(server *mcp.Server) {
	mcp.AddTool(server, &mcp.Tool{
		Name:        "preview_payment_plan",
		Description: "Preview an invoice in INR paise and split the discounted total into payments. No invoice is issued.",
		Annotations: &mcp.ToolAnnotations{ReadOnlyHint: true},
	}, h.PreviewPlan)
}
