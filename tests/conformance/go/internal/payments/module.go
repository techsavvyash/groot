package payments

import (
	"example.org/checkout/internal/payments/ports/inbound"
	"github.com/techsavvyash/groot/runtimes/go"
)

var Module = groot.Module{Name: "payments", Services: groot.Services(
	groot.Provide(NewPaymentService).As(
		groot.Port[inbound.PaymentRefunder](),
		groot.Port[inbound.PaymentCreator](),
	),
)}

type PaymentService struct{}

func NewPaymentService() *PaymentService { panic("inspect must never construct the service") }
func (*PaymentService) Create()          {}
func (*PaymentService) Refund()          {}
