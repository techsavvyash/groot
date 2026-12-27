package inbound

import "context"

type PlanLister interface {
	Counts(context.Context) ([]int64, error)
}
