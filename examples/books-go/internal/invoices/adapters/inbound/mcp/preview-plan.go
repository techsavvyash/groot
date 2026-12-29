package mcptools

import (
	"context"

	"example.com/books-go/internal/invoices/domain"
	"example.com/books-go/internal/invoices/ports/inbound"
	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/techsavvyash/groot/runtimes/go/mcpx"
)

type PreviewPlanInput struct {
	Units    int64 `json:"units" jsonschema:"Number of units from 1 to 100000"`
	Price    int64 `json:"price_paise" jsonschema:"Unit price in INR paise from 1 to 1000000000"`
	Payments int64 `json:"payments" jsonschema:"Requested payment count under the current store policy"`
}

type PreviewPlanOutput struct {
	Total       int64   `json:"total_paise" jsonschema:"Discounted total in INR paise"`
	Instalments []int64 `json:"instalments_paise" jsonschema:"Individual payments in INR paise"`
}

func RegisterPreviewPlan(server *mcp.Server, preview inbound.Preview, plans inbound.PlanSplitter) {
	NewPaymentsController(preview, plans).RegisterPreviewPlan(server)
}

func (c *PaymentsController) RegisterPreviewPlan(server *mcp.Server) {
	mcp.AddTool(server, &mcp.Tool{
		Name:        "preview_payment_plan",
		Description: "Preview an invoice in INR paise and split the discounted total into payments. No invoice is issued.",
		Annotations: &mcp.ToolAnnotations{ReadOnlyHint: true},
		Meta:        mcp.Meta{"groot.dev/operationId": "operation:invoices/preview-plan", "groot.dev/uses": []string{"operation:invoices/preview", "operation:invoices/plan-splitter"}},
		// The SDK infers a nullable array from a Go slice. Successful plans
		// always have one or more instalments.
		OutputSchema: map[string]any{
			"type": "object", "additionalProperties": false,
			"required": []string{"total_paise", "instalments_paise"},
			"properties": map[string]any{
				"total_paise": map[string]any{"type": "integer", "description": "Discounted total in INR paise"},
				"instalments_paise": map[string]any{
					"type": "array", "minItems": 1, "maxItems": 120,
					"items":       map[string]any{"type": "integer"},
					"description": "Individual payments in INR paise",
				},
			},
		},
	}, c.previewPlan)
}

func (c *PaymentsController) previewPlan(ctx context.Context, _ *mcp.CallToolRequest, input PreviewPlanInput) (*mcp.CallToolResult, PreviewPlanOutput, error) {
	totals, err := c.preview.Calculate(input.Units, input.Price)
	if err != nil {
		return mcpx.Public(ctx, err, domain.ErrInvalidLine), PreviewPlanOutput{}, nil
	}
	amounts, err := c.plans.Split(ctx, totals.Total, input.Payments)
	if err != nil {
		return mcpx.Public(ctx, err, inbound.ErrPlanUnavailable, inbound.ErrPlanStoreUnavailable), PreviewPlanOutput{}, nil
	}
	return nil, PreviewPlanOutput{Total: totals.Total, Instalments: amounts}, nil
}
