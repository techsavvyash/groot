// Package httpx maps catalog failures to Huma responses.
package httpx

import (
	"context"
	"net/http"
	"sync"

	"github.com/danielgtaylor/huma/v2"
	"github.com/techsavvyash/groot/runtimes/go/fault"
	"github.com/techsavvyash/groot/runtimes/go/transport"
)

type PublicError struct {
	Status  int    `json:"-"`
	Code    string `json:"code"`
	Message string `json:"message"`
}

func (e *PublicError) GetStatus() int { return e.Status }
func (e *PublicError) Error() string  { return e.Message }

var install sync.Once

// Install configures Huma's process-wide default before any registrations.
// It must never capture request or application-specific state.
func Install() {
	install.Do(func() {
		huma.NewError = func(status int, _ string, _ ...error) huma.StatusError {
			if status >= 400 && status < 500 {
				return &PublicError{status, "groot.invalid_request", "Invalid request"}
			}
			return &PublicError{status, "groot.internal", "Internal error"}
		}
	})
}

func Public(ctx context.Context, err error, allowed ...error) *PublicError {
	d := fault.Resolve(ctx, err, allowed...)
	fault.ObserveCode(ctx, d.Code)
	status := http.StatusInternalServerError
	switch d.Kind {
	case fault.Invalid:
		status = http.StatusBadRequest
	case fault.Unavailable:
		status = http.StatusServiceUnavailable
	}
	return &PublicError{status, d.Code, d.Message}
}

// Transport declares the native Huma host.
func Transport() transport.Declaration { return transport.HTTP() }
