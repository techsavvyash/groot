package app

import (
	"context"
	"fmt"
	"slices"

	"example.com/books-go/internal/invoices/ports/inbound"
	"example.com/books-go/internal/invoices/ports/outbound"
)

type Plans struct{ store outbound.PlanStore }

const maxPayments = 120

func NewPlans(store outbound.PlanStore) *Plans { return &Plans{store: store} }

func (p *Plans) Counts(ctx context.Context) ([]int64, error) {
	counts, err := p.store.Counts(ctx)
	if err != nil {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		return nil, fmt.Errorf("%w: %w", inbound.ErrPlanStoreUnavailable, err)
	}
	return counts, nil
}

func (p *Plans) Split(ctx context.Context, total, count int64) ([]int64, error) {
	if count < 1 || count > maxPayments || total < count {
		return nil, inbound.ErrPlanUnavailable
	}
	counts, err := p.Counts(ctx)
	if err != nil {
		return nil, err
	}
	if !slices.Contains(counts, count) {
		return nil, inbound.ErrPlanUnavailable
	}
	amounts := make([]int64, count)
	for i := range amounts {
		amounts[i] = total / count
	}
	amounts[0] += total % count
	return amounts, nil
}
