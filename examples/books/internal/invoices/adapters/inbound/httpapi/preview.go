package httpapi

import (
	"context"

	"github.com/techsavvyash/groot/examples/books/internal/invoices/domain"
	"github.com/techsavvyash/groot/runtimes/go/httpx"
)

type PreviewInput struct{ Body PreviewRequest }

type PreviewRequest struct {
	Quantity int64 `json:"quantity" minimum:"1" maximum:"100000" example:"12" doc:"Number of units"`
	Unit     int64 `json:"unit_price_paise" minimum:"1" maximum:"1000000000" example:"10000" doc:"Price per unit in INR paise"`
}

type PreviewOutput struct{ Body PreviewResponse }

type PreviewResponse struct {
	Subtotal int64 `json:"subtotal_paise"`
	Discount int64 `json:"discount_paise"`
	Total    int64 `json:"total_paise"`
}

func (h *Handler) Preview(ctx context.Context, in *PreviewInput) (*PreviewOutput, error) {
	t, err := h.preview.Calculate(in.Body.Quantity, in.Body.Unit)
	if err != nil {
		return nil, httpx.Public(ctx, err, domain.ErrInvalidLine)
	}
	return &PreviewOutput{Body: PreviewResponse{
		Subtotal: t.Subtotal,
		Discount: t.Discount,
		Total:    t.Total,
	}}, nil
}
