package httpapi

import (
	"context"

	"github.com/techsavvyash/groot/examples/books/internal/invoices/ports/inbound"
	"github.com/techsavvyash/groot/runtimes/go/httpx"
)

type PlansResponse struct {
	Counts []int64 `json:"counts" nullable:"false"`
}
type PlansOutput struct{ Body PlansResponse }

func listPlans(plans inbound.PlanLister) func(context.Context, *struct{}) (*PlansOutput, error) {
	return func(ctx context.Context, _ *struct{}) (*PlansOutput, error) {
		counts, err := plans.Counts(ctx)
		if err != nil {
			return nil, httpx.Public(ctx, err, inbound.ErrStore)
		}
		return &PlansOutput{Body: PlansResponse{Counts: counts}}, nil
	}
}
