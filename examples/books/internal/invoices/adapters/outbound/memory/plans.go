package memory

import "context"

type Plans struct{ counts []int64 }

func NewPlans() *Plans { return &Plans{counts: []int64{1, 3}} }

func (p *Plans) Counts(ctx context.Context) ([]int64, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	return append([]int64{}, p.counts...), nil
}
