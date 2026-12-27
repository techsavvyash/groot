package inbound

import "errors"

// ErrPlanStoreUnavailable classifies plan-store-unavailable failures.
var ErrPlanStoreUnavailable = errors.New("Plan store unavailable")
