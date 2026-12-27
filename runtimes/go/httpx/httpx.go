// Package httpx maps catalog failures to Huma responses.
package httpx

import (
	"context"
	"net/http"
	"reflect"
	"strconv"
	"sync"

	"github.com/danielgtaylor/huma/v2"
	"github.com/techsavvyash/groot/runtimes/go/fault"
	"github.com/techsavvyash/groot/runtimes/go/transport"
)

type PublicError struct {
	Status  int                `json:"-"`
	Code    string             `json:"code"`
	Message string             `json:"message"`
	Details map[string]any     `json:"details,omitempty"`
	Fields  []fault.FieldIssue `json:"fields,omitempty"`
}

func (e *PublicError) GetStatus() int { return e.Status }
func (e *PublicError) Error() string  { return e.Message }

var install sync.Once

// Install configures Huma's process-wide default for legacy hosts.
// Deprecated: Use Configure to configure an individual Huma API.
func Install() {
	install.Do(func() {
		huma.NewError = func(status int, _ string, _ ...error) huma.StatusError {
			return safeError(status)
		}
	})
}

// Configure installs safe public error responses on this Huma host.
func Configure(config *huma.Config) {
	registry := config.OpenAPI.Components.Schemas
	registry.RegisterTypeAlias(reflect.TypeFor[huma.ErrorModel](), reflect.TypeFor[PublicError]())
	config.OnAddOperation = append(config.OnAddOperation, func(_ *huma.OpenAPI, op *huma.Operation) {
		schema := registry.Schema(reflect.TypeFor[PublicError](), true, "PublicError")
		for status, response := range op.Responses {
			if status == strconv.Itoa(op.DefaultStatus) || response == nil {
				continue
			}
			media := response.Content["application/problem+json"]
			if media != nil && media.Schema != nil && media.Schema.Ref == schema.Ref {
				delete(response.Content, "application/problem+json")
				response.Content["application/json"] = media
			}
		}
	})
	config.Transformers = append(config.Transformers, func(ctx huma.Context, status string, value any) (any, error) {
		model, ok := value.(*huma.ErrorModel)
		if !ok {
			return value, nil
		}
		code, err := strconv.Atoi(status)
		if err != nil || code < 300 {
			return value, nil
		}
		current := safeError(code)
		if current.Code == "groot.invalid_request" {
			current.Fields = validationFields(registry, ctx.Operation(), model.Errors)
		}
		if writer, ok := ctx.BodyWriter().(http.ResponseWriter); ok {
			switch writer.Header().Get("Content-Type") {
			case "application/problem+json":
				ctx.SetHeader("Content-Type", "application/json")
			case "application/problem+cbor":
				ctx.SetHeader("Content-Type", "application/cbor")
			}
		}
		return current, nil
	})
}

func safeError(status int) *PublicError {
	if status >= 400 && status < 500 {
		return &PublicError{Status: status, Code: "groot.invalid_request", Message: "Invalid request"}
	}
	return &PublicError{Status: status, Code: "groot.internal", Message: "Internal error"}
}

func Public(ctx context.Context, err error, allowed ...error) *PublicError {
	d := fault.Resolve(ctx, err, allowed...)
	fault.ObserveCode(ctx, d.Code)
	return &PublicError{Status: d.Kind.Status(), Code: d.Code, Message: d.Message, Details: d.PublicDetails()}
}

// Transport declares the native Huma host.
func Transport() transport.Declaration { return transport.HTTP() }
