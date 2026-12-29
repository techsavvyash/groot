package httpapi

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"

	"example.com/books-go/internal/invoices/domain"
	"example.com/books-go/internal/invoices/ports/inbound"
	"github.com/danielgtaylor/huma/v2"
	"github.com/danielgtaylor/huma/v2/validation"
	"github.com/techsavvyash/groot/runtimes/go/httpx"
)

type PreviewInput struct{ Body PreviewRequest }

type PreviewRequest struct {
	Quantity httpx.JSONInt64 `json:"quantity" minimum:"1" maximum:"100000" example:"12" doc:"Number of units"`
	Unit     httpx.JSONInt64 `json:"unit_price_paise" minimum:"1" maximum:"1000000000" example:"10000" doc:"Price per unit in INR paise"`
}

// UnmarshalJSON enforces the two exact wire names in the closed preview DTO.
func (input *PreviewRequest) UnmarshalJSON(data []byte) error {
	var fields map[string]httpx.JSONInt64
	if err := json.Unmarshal(data, &fields); err != nil {
		return err
	}
	quantity, hasQuantity := fields["quantity"]
	unit, hasUnit := fields["unit_price_paise"]
	// Huma also accepts case-insensitive matches during schema validation.
	// Report the declared key when the exact JSON name is missing.
	if !hasQuantity {
		return errors.New(huma.ErrorFormatter(validation.MsgExpectedRequiredProperty, "quantity"))
	}
	if !hasUnit {
		return errors.New(huma.ErrorFormatter(validation.MsgExpectedRequiredProperty, "unit_price_paise"))
	}
	if len(fields) != 2 {
		return errors.New("invalid invoice preview fields")
	}
	*input = PreviewRequest{Quantity: quantity, Unit: unit}
	return nil
}

type PreviewOutput struct{ Body PreviewResponse }

type PreviewResponse struct {
	Subtotal int64 `json:"subtotal_paise"`
	Discount int64 `json:"discount_paise"`
	Total    int64 `json:"total_paise"`
}

func RegisterPreview(api huma.API, preview inbound.Preview) {
	NewInvoicesController(preview).RegisterPreview(api)
}

func (c *InvoicesController) RegisterPreview(api huma.API) {
	huma.Register(api, huma.Operation{
		OperationID: "previewInvoice",
		Method:      http.MethodPost,
		Path:        "/v1/invoices/preview",
		Summary:     "Preview an invoice in INR paise",
		Tags:        []string{"Invoices"},
		Errors:      []int{400, 413, 415, 422},
		Metadata:    map[string]any{"groot.dev/operationId": "operation:invoices/preview", "groot.dev/uses": []string{}},
	}, c.previewInvoice)
}

func (c *InvoicesController) previewInvoice(ctx context.Context, input *PreviewInput) (*PreviewOutput, error) {
	totals, err := c.preview.Calculate(int64(input.Body.Quantity), int64(input.Body.Unit))
	if err != nil {
		return nil, httpx.Public(ctx, err, domain.ErrInvalidLine)
	}
	return &PreviewOutput{Body: PreviewResponse{
		Subtotal: totals.Subtotal,
		Discount: totals.Discount,
		Total:    totals.Total,
	}}, nil
}
