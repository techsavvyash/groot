package app

import (
	"context"
	"fmt"
	"slices"

	"github.com/techsavvyash/groot/examples/books/internal/invoices/ports/inbound"
	"github.com/techsavvyash/groot/examples/books/internal/invoices/ports/outbound"
)

type Plans struct{ store outbound.PlanStore }

func NewPlans(store outbound.PlanStore) *Plans { return &Plans{store: store} }

func (p *Plans) Counts(ctx context.Context) ([]int64, error) {
	counts, err := p.store.Counts(ctx)
	if err != nil {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		return nil, fmt.Errorf("%w: %w", inbound.ErrStore, err)
	}
	return counts, nil
}

func (p *Plans) Split(ctx context.Context, total, count int64) ([]int64, error) {
	counts, err := p.Counts(ctx)
	if err != nil {
		return nil, err
	}
	if !slices.Contains(counts, count) || total < count {
		return nil, inbound.ErrPlan
	}
	amounts := make([]int64, count)
	for i := range amounts {
		amounts[i] = total / count
	}
	amounts[0] += total % count
	return amounts, nil
}
