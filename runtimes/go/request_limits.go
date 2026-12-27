package groot

import (
	"errors"
	"fmt"
	"maps"
	"math"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/danielgtaylor/huma/v2"
	"github.com/techsavvyash/groot/runtimes/go/transport"
)

// RequestLimits overrides the request body limit and deadline for a native route.
// A zero field inherits the corresponding host limit.
type RequestLimits struct {
	BodyBytes      int64
	RequestTimeout time.Duration
}

type hostWriterKey struct{}

func (limits RequestLimits) valid() bool {
	return limits.BodyBytes >= 0 && limits.BodyBytes < math.MaxInt64 && limits.RequestTimeout >= 0
}

func snapshotRouteLimits(routes map[string]RequestLimits) (map[string]RequestLimits, error) {
	for pattern, limits := range routes {
		if !limits.valid() || !validRequestPattern(pattern) {
			return nil, errors.New("invalid HTTP route request limits")
		}
	}
	return maps.Clone(routes), nil
}

func validRequestPattern(pattern string) (valid bool) {
	method, path, ok := strings.Cut(pattern, " ")
	if !ok || !validHTTPToken(method) || method != strings.ToUpper(method) ||
		!strings.HasPrefix(path, "/") || strings.ContainsAny(path, " \t\r\n?#") || transport.ReservedPath(path) {
		return false
	}
	defer func() {
		if recover() != nil {
			valid = false
		}
	}()
	http.NewServeMux().Handle(pattern, http.NotFoundHandler())
	return true
}

func (limits Limits) forPattern(pattern string) RequestLimits {
	route := limits.HTTPRoutes[pattern]
	if route.BodyBytes == 0 {
		route.BodyBytes = limits.BodyBytes
	}
	if route.RequestTimeout == 0 {
		route.RequestTimeout = limits.RequestTimeout
	}
	return route
}

func (rt *Runtime) checkHTTPRouteLimits() error {
	if !rt.httpEnabled {
		return nil
	}
	for _, pattern := range slices.Sorted(maps.Keys(rt.limits.HTTPRoutes)) {
		if _, known := rt.businessRoutes.Load(pattern); !known {
			return fmt.Errorf("HTTP request limits refer to an unregistered route %q", pattern)
		}
	}
	var invalid string
	rt.routeLimitErrors.Range(func(pattern, _ any) bool {
		invalid = pattern.(string)
		return false
	})
	if invalid != "" {
		return fmt.Errorf("set Huma MaxBodyBytes above the configured request limit for grouped route %q", invalid)
	}
	return nil
}

func (rt *Runtime) applyNativeBodyLimit(op *huma.Operation, pattern string, direct bool) {
	const humaDefaultBodyBytes = 1 << 20
	explicit := rt.limits.HTTPRoutes[pattern].BodyBytes != 0
	if !explicit && op.MaxBodyBytes != humaDefaultBodyBytes {
		return
	}
	limit := rt.limits.forPattern(pattern).BodyBytes
	if direct {
		// Huma rejects a body whose size is equal to its limit. Admission
		// already enforced the inclusive number of bytes configured by Groot.
		op.MaxBodyBytes = limit + 1
	} else if (explicit || limit > humaDefaultBodyBytes) && op.RequestBody != nil &&
		op.MaxBodyBytes > 0 && op.MaxBodyBytes <= limit {
		// Huma groups copy the operation for the adapter, while their body
		// reader still uses the operation passed to huma.Register.
		rt.routeLimitErrors.Store(pattern, true)
	}
}
