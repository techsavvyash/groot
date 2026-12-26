package mcptools

import (
	"context"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/techsavvyash/groot/examples/books/internal/invoices/domain"
	"github.com/techsavvyash/groot/examples/books/internal/invoices/ports/inbound"
	"github.com/techsavvyash/groot/runtimes/go/mcpx"
)

type PlanInput struct {
	Units    int64 `json:"units" jsonschema:"Number of units (1 to 100000)"`
	Price    int64 `json:"price_paise" jsonschema:"Unit price in INR paise (1 to 1000000000)"`
	Payments int64 `json:"payments" jsonschema:"Requested payment count under current store policy"`
}
type PlanOutput struct {
	Total       int64   `json:"total_paise" jsonschema:"Discounted total in INR paise"`
	Instalments []int64 `json:"instalments_paise" jsonschema:"Individual payments in INR paise"`
}

func (h *Handler) PreviewPlan(ctx context.Context, _ *mcp.CallToolRequest, in PlanInput) (*mcp.CallToolResult, PlanOutput, error) {
	t, err := h.preview.Calculate(in.Units, in.Price)
	if err != nil {
		return mcpx.Public(ctx, err, domain.ErrInvalidLine), PlanOutput{}, nil
	}
	a, err := h.plans.Split(ctx, t.Total, in.Payments)
	if err != nil {
		return mcpx.Public(ctx, err, inbound.ErrPlan, inbound.ErrStore), PlanOutput{}, nil
	}
	return nil, PlanOutput{Total: t.Total, Instalments: a}, nil
}
