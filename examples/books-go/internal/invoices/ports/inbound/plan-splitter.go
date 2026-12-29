package inbound

import "context"

type PlanSplitter interface {
	Split(ctx context.Context, total, count int64) ([]int64, error)
}
