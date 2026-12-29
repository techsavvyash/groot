package httpapi

import (
	"context"
	"net/http"

	"example.com/books-go/internal/invoices/ports/inbound"
	"github.com/danielgtaylor/huma/v2"
	"github.com/techsavvyash/groot/runtimes/go/httpx"
)

type ListPlansOutput struct {
	Body ListPlansResponse
}

type ListPlansResponse struct {
	Counts []int64 `json:"counts" nullable:"false" maxItems:"120"`
}

func RegisterListPlans(api huma.API, plans inbound.PlanLister) {
	huma.Register(api, huma.Operation{
		OperationID: "listPaymentPlans",
		Method:      http.MethodGet,
		Path:        "/v1/payment-plans",
		Summary:     "List available payment counts",
		Tags:        []string{"Invoices"},
		Errors:      []int{503},
		Metadata:    map[string]any{"groot.dev/operationId": "operation:invoices/list-plans", "groot.dev/uses": []string{"operation:invoices/plan-lister"}},
	}, func(ctx context.Context, _ *struct{}) (*ListPlansOutput, error) {
		counts, err := plans.Counts(ctx)
		if err != nil {
			return nil, httpx.Public(ctx, err, inbound.ErrPlanStoreUnavailable)
		}
		return &ListPlansOutput{Body: ListPlansResponse{Counts: counts}}, nil
	})
}
