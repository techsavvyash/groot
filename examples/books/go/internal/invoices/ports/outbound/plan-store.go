package outbound

import "context"

type PlanStore interface {
	Counts(context.Context) ([]int64, error)
}
