// Package fault maps Go sentinel errors to safe, stable application failures.
package fault

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"net/http"
	"reflect"
	"regexp"
	"strings"
)

type Kind string

const (
	Invalid            Kind = "invalid"
	NotFound           Kind = "not_found"
	Conflict           Kind = "conflict"
	PreconditionFailed Kind = "precondition_failed"
	Unavailable        Kind = "unavailable"
	Internal           Kind = "internal"
)

// Status maps a fault kind to its corresponding HTTP status.
func (kind Kind) Status() int {
	switch kind {
	case Invalid:
		return http.StatusBadRequest
	case NotFound:
		return http.StatusNotFound
	case Conflict:
		return http.StatusConflict
	case PreconditionFailed:
		return http.StatusPreconditionFailed
	case Unavailable:
		return http.StatusServiceUnavailable
	default:
		return http.StatusInternalServerError
	}
}

type Definition struct {
	cause        error
	Code         string
	Kind         Kind
	Message      string
	Details      Details
	values       map[string]any
	extraDetails bool
}

// PublicDetails returns the validated values from the resolved error.
func (d Definition) PublicDetails() map[string]any { return maps.Clone(d.values) }

type Catalog []Definition

var publicCode = regexp.MustCompile(`^[a-z][a-z0-9_-]*(\.[a-z][a-z0-9_-]*)+$`)

// ValidPublic checks the bounded literal fields safe for the public contract.
func ValidPublic(code string, kind Kind, message string) bool {
	return len(code) <= 80 && publicCode.MatchString(code) && !strings.HasPrefix(code, "groot.") &&
		kind.Status() != http.StatusInternalServerError && len(message) <= 512 && strings.TrimSpace(message) != "" &&
		strings.IndexFunc(message, func(r rune) bool { return r < 32 || r == 127 }) < 0
}

func Define(cause error, code string, kind Kind, message string, details ...Details) Definition {
	definition := Definition{cause: cause, Code: code, Kind: kind, Message: message}
	if len(details) == 1 {
		definition.Details = maps.Clone(details[0])
	}
	definition.extraDetails = len(details) > 1
	return definition
}

// Registry is an immutable snapshot of the application's catalogs.
type Registry struct {
	entries Catalog
	byCode  map[string]Definition
}

func New(catalogs ...Catalog) (*Registry, error) {
	r := &Registry{byCode: make(map[string]Definition)}
	seen := map[error]bool{}
	for _, catalog := range catalogs {
		for _, d := range catalog {
			if !ValidPublic(d.Code, d.Kind, d.Message) || d.extraDetails || !ValidDetails(d.Details) {
				return nil, errors.New("invalid fault definition")
			}
			cause := reflect.ValueOf(d.cause)
			if !cause.IsValid() || !cause.Comparable() || (cause.Kind() == reflect.Pointer && cause.IsNil()) {
				return nil, fmt.Errorf("fault %q requires a non-nil, comparable sentinel", d.Code)
			}

			if _, ok := r.byCode[d.Code]; ok || seen[d.cause] {
				return nil, fmt.Errorf("duplicate fault code or sentinel for %q", d.Code)
			}
			d.Details = maps.Clone(d.Details)
			seen[d.cause] = true
			r.byCode[d.Code] = d
			r.entries = append(r.entries, d)
		}
	}
	return r, nil
}

func (r *Registry) Lookup(code string) (Definition, bool) {
	d, ok := r.byCode[code]
	d.Details = maps.Clone(d.Details)
	return d, ok
}

type registryKey struct{}

func (r *Registry) WithContext(ctx context.Context) context.Context {
	return context.WithValue(ctx, registryKey{}, r)
}

// Resolve returns a classified cause only when the operation declares it.
// Traverse wrappers and joins outside-in so catalog order cannot mask a
// higher-level sentinel. Never expose a nested cause of a denied failure.
func Resolve(ctx context.Context, err error, allowed ...error) (result Definition) {
	fallback := Definition{Code: "groot.internal", Kind: Internal, Message: "Internal error"}
	defer func() {
		if recover() != nil {
			result = fallback
		}
	}()
	registry, _ := ctx.Value(registryKey{}).(*Registry)
	if registry != nil {
		budget := 128
		if d, values, ok := registry.find(err, nil, &budget); ok {
			for _, target := range allowed {
				if target == d.cause {
					if len(d.Details) != 0 || values != nil {
						projected, ok := d.Details.validateValues(values)
						if !ok {
							return fallback
						}
						d.values = projected
					}
					d.Details = maps.Clone(d.Details)
					return d
				}
			}
		}
	}
	return fallback
}

func (r *Registry) find(err error, values map[string]any, budget *int) (Definition, map[string]any, bool) {
	for err != nil && *budget > 0 {
		*budget -= 1
		if wrapped, ok := err.(*detailedError); ok && values == nil {
			values = wrapped.values
		}
		for _, d := range r.entries {
			if err == d.cause {
				return d, values, true
			}
			if matcher, ok := err.(interface{ Is(error) bool }); ok && matcher.Is(d.cause) {
				return d, values, true
			}
		}
		if joined, ok := err.(interface{ Unwrap() []error }); ok {
			for _, cause := range joined.Unwrap() {
				if d, values, ok := r.find(cause, values, budget); ok {
					return d, values, true
				}
			}
			break
		}
		err = errors.Unwrap(err)
	}
	return Definition{}, nil, false
}
