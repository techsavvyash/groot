package fault

import (
	"context"
	"sync/atomic"
)

type observationKey struct{}

// CaptureCode associates a request-local classification with an HTTP operation.
func CaptureCode(ctx context.Context) (context.Context, func() string) {
	var code atomic.Pointer[string]
	return context.WithValue(ctx, observationKey{}, &code), func() string {
		if value := code.Load(); value != nil {
			return *value
		}
		return ""
	}
}

// ObserveCode supplies the public failure selected by the transport mapper.
func ObserveCode(ctx context.Context, code string) {
	if value, ok := ctx.Value(observationKey{}).(*atomic.Pointer[string]); ok {
		value.Store(&code)
	}
}
