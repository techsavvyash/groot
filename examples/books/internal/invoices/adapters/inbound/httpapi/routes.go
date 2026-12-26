package httpapi

import (
	"net/http"

	"github.com/danielgtaylor/huma/v2"
	"github.com/techsavvyash/groot/examples/books/internal/invoices/ports/inbound"
)

type Handler struct{ preview inbound.Previewer }

func NewHandler(preview inbound.Previewer) *Handler {
	return &Handler{preview: preview}
}

func (h *Handler) Register(api huma.API) {
	huma.Register(api, huma.Operation{
		OperationID: "previewInvoice",
		Method:      http.MethodPost,
		Path:        "/v1/invoices/preview",
		Summary:     "Preview an invoice in INR paise",
		Tags:        []string{"Invoices"},
		Errors:      []int{400, 413, 415},
	}, h.Preview)
}

func RegisterPlans(api huma.API, plans inbound.PlanLister) {
	huma.Register(api, huma.Operation{
		OperationID: "listPaymentPlans",
		Method:      http.MethodGet,
		Path:        "/v1/payment-plans",
		Summary:     "List available payment counts",
		Tags:        []string{"Invoices"},
		Errors:      []int{503},
	}, listPlans(plans))
}
