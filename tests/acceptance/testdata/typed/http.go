package httpapi

import (
	"context"
	"net/http"

	"example.com/shipping/internal/shipping/ports/inbound"
	"github.com/danielgtaylor/huma/v2"
)

type Line struct {
	SKU  string `json:"sku" minLength:"3"`
	Zone string `json:"zone" enum:"city,remote"`
}
type EstimateInput struct {
	Body struct {
		Items []Line  `json:"items"`
		Note  *string `json:"note,omitempty" nullable:"true"`
	}
}
type Receipt struct {
	SKU   string `json:"sku"`
	Count int    `json:"count"`
}
type EstimateOutput struct {
	Body struct {
		Receipt Receipt `json:"receipt"`
	}
}

func RegisterEstimate(api huma.API, quote inbound.Quote) {
	huma.Register(api, huma.Operation{
		OperationID: "shipping_estimate", Method: http.MethodPost, Path: "/v2/rates", Summary: "Price a shipment",
		Metadata: map[string]any{"groot.dev/operationId": "operation:shipping/estimate"},
	}, func(ctx context.Context, input *EstimateInput) (*EstimateOutput, error) {
		value := "empty"
		if len(input.Body.Items) > 0 {
			value = input.Body.Items[0].SKU
		}
		sku, err := quote.Execute(ctx, value)
		if err != nil {
			return nil, huma.Error500InternalServerError("Internal error")
		}
		out := new(EstimateOutput)
		out.Body.Receipt = Receipt{SKU: sku, Count: len(input.Body.Items)}
		return out, nil
	})
}
