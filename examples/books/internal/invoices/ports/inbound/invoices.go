package inbound

import (
	"context"
	"errors"

	"github.com/techsavvyash/groot/examples/books/internal/invoices/domain"
)

var (
	ErrPlan  = errors.New("payment plan unavailable")
	ErrStore = errors.New("payment plan store unavailable")
)

type Previewer interface {
	Calculate(quantity, unitPaise int64) (domain.Totals, error)
}

type PlanLister interface {
	Counts(context.Context) ([]int64, error)
}

type PlanSplitter interface {
	Split(ctx context.Context, total, count int64) ([]int64, error)
}
