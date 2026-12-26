// Package fault maps Go sentinel errors to safe, stable application failures.
package fault

import (
	"context"
	"errors"
	"fmt"
	"reflect"
	"strings"
)

type Kind string

const (
	Invalid     Kind = "invalid"
	Unavailable Kind = "unavailable"
	Internal    Kind = "internal"
)

type Definition struct {
	cause   error
	Code    string
	Kind    Kind
	Message string
}

type Catalog []Definition

func Define(cause error, code string, kind Kind, message string) Definition {
	return Definition{cause, code, kind, message}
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
			cause := reflect.ValueOf(d.cause)
			if !cause.IsValid() || !cause.Comparable() || (cause.Kind() == reflect.Pointer && cause.IsNil()) {
				return nil, fmt.Errorf("fault %q requires a non-nil, comparable sentinel", d.Code)
			}
			if strings.TrimSpace(d.Message) == "" || strings.TrimSpace(d.Code) == "" ||
				strings.HasPrefix(d.Code, "groot.") || (d.Kind != Invalid && d.Kind != Unavailable) {
				return nil, fmt.Errorf("invalid fault definition %q", d.Code)
			}
			if _, ok := r.byCode[d.Code]; ok || seen[d.cause] {
				return nil, fmt.Errorf("duplicate fault code or sentinel for %q", d.Code)
			}
			seen[d.cause] = true
			r.byCode[d.Code] = d
			r.entries = append(r.entries, d)
		}
	}
	return r, nil
}

func (r *Registry) Lookup(code string) (Definition, bool) {
	d, ok := r.byCode[code]
	return d, ok
}

type registryKey struct{}

func (r *Registry) WithContext(ctx context.Context) context.Context {
	return context.WithValue(ctx, registryKey{}, r)
}

// Resolve returns a classified cause only when the operation declares it.
// Traverse wrappers and joins outside-in so catalog order cannot mask a
// higher-level sentinel. Never expose a nested cause of a denied failure.
func Resolve(ctx context.Context, err error, allowed ...error) Definition {
	r, _ := ctx.Value(registryKey{}).(*Registry)
	if r != nil {
		if d, ok := r.find(err); ok {
			for _, target := range allowed {
				if target == d.cause {
					return d
				}
			}
		}
	}
	return Definition{Code: "groot.internal", Kind: Internal, Message: "Internal error"}
}

func (r *Registry) find(err error) (Definition, bool) {
	for err != nil {
		for _, d := range r.entries {
			if err == d.cause {
				return d, true
			}
			if matcher, ok := err.(interface{ Is(error) bool }); ok && matcher.Is(d.cause) {
				return d, true
			}
		}
		if joined, ok := err.(interface{ Unwrap() []error }); ok {
			for _, cause := range joined.Unwrap() {
				if d, ok := r.find(cause); ok {
					return d, true
				}
			}
			break
		}
		err = errors.Unwrap(err)
	}
	return Definition{}, false
}
