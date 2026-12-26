package outbound

import "context"

// Counts returns a fresh sorted snapshot of distinct positive payment counts.
// An empty slice disables all plans. A failed read must return an error.
type PlanStore interface {
	Counts(context.Context) ([]int64, error)
}
