package mcptools

import (
	"context"

	"example.com/shipping/internal/shipping/ports/inbound"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

type EstimateInput struct {
	Parcel string `json:"parcel"`
}
type EstimateOutput struct {
	Label string `json:"label"`
}

func RegisterEstimate(server *mcp.Server, quote inbound.Quote) {
	mcp.AddTool(server, &mcp.Tool{
		Name: "calculate_rate", Description: "Price one parcel",
		Meta: mcp.Meta{"groot.dev/operationId": "operation:shipping/estimate"},
	}, func(ctx context.Context, _ *mcp.CallToolRequest, input EstimateInput) (*mcp.CallToolResult, EstimateOutput, error) {
		label, err := quote.Execute(ctx, input.Parcel)
		return nil, EstimateOutput{Label: label}, err
	})
}
