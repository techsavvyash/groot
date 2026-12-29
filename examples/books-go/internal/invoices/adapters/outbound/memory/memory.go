package memory

import (
	"context"

	"example.com/books-go/internal/invoices/ports/outbound"
)

var _ outbound.PlanStore = (*Memory)(nil)

type Memory struct{ counts []int64 }

func NewMemory() *Memory { return &Memory{counts: []int64{1, 3}} }

func (p *Memory) Counts(ctx context.Context) ([]int64, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	return append([]int64{}, p.counts...), nil
}
