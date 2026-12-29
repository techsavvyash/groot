package app_test

import (
	"context"
	"errors"
	"slices"
	"testing"

	"example.com/books-go/internal/invoices/app"
	"example.com/books-go/internal/invoices/ports/inbound"
)

type store struct{ err error }

func (s store) Counts(ctx context.Context) ([]int64, error) {
	if ctx.Err() != nil {
		return nil, ctx.Err()
	}
	return []int64{1, 3}, s.err
}

func TestPlans(t *testing.T) {
	ctx := t.Context()
	p := app.NewPlans(store{})
	got, err := p.Split(ctx, 100, 3)
	if err != nil || !slices.Equal(got, []int64{34, 33, 33}) {
		t.Fatalf("got %v, %v", got, err)
	}
	for _, count := range []int64{-1, 0, 2, 4, 121} {
		if _, err := p.Split(ctx, 100, count); !errors.Is(err, inbound.ErrPlanUnavailable) {
			t.Errorf("count %d, got %v", count, err)
		}
	}
	if _, err := p.Split(ctx, 2, 3); !errors.Is(err, inbound.ErrPlanUnavailable) {
		t.Errorf("expected insufficient amount, got %v", err)
	}
}

func TestPlansReadError(t *testing.T) {
	cause := errors.New("read failed")
	p := app.NewPlans(store{err: cause})
	if _, err := p.Split(t.Context(), 100, 3); !errors.Is(err, inbound.ErrPlanStoreUnavailable) || !errors.Is(err, cause) {
		t.Errorf("expected store error with original cause, got %v", err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := p.Counts(ctx); !errors.Is(err, context.Canceled) || errors.Is(err, inbound.ErrPlanStoreUnavailable) {
		t.Errorf("expected cancellation, got %v", err)
	}
}
