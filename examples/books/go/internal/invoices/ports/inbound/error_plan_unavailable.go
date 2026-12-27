package inbound

import "errors"

// ErrPlanUnavailable classifies plan-unavailable failures.
var ErrPlanUnavailable = errors.New("Plan unavailable")
