package groot

import (
	"context"
	"encoding/json"
	"errors"
	"maps"
	"net/http"
	"reflect"
	"slices"
	"strconv"
	"strings"

	"github.com/danielgtaylor/huma/v2"
	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/techsavvyash/groot/runtimes/go/fault"
	"github.com/techsavvyash/groot/runtimes/go/httpx"
)

// AnnotateErrors adds catalog-backed failure contracts to the native
// descriptions before the runtime starts accepting requests.
func AnnotateErrors(rt *Runtime, encoded string) error {
	var contracts []fault.OperationContract
	if err := json.Unmarshal([]byte(encoded), &contracts); err != nil {
		return errors.New("invalid generated error contracts")
	}
	tools := make(map[string][]fault.PublicContract)
	toolOperations := make(map[string][]fault.PublicContract)
	for _, contract := range contracts {
		if contract.Tool != "" || contract.ToolOperationID != "" {
			if contract.Tool != "" {
				tools[contract.Tool] = slices.Clone(contract.Errors)
			}
			if contract.ToolOperationID != "" {
				toolOperations[contract.ToolOperationID] = slices.Clone(contract.Errors)
			}
			continue
		}
		if contract.OperationID == "" && contract.Path == "" {
			continue
		}
		api := rt.HTTP.OpenAPI()
		for path, item := range api.Paths {
			for _, operation := range operations(item) {
				if operation == nil {
					continue
				}
				if contract.OperationID != "" && operation.OperationID != contract.OperationID ||
					contract.OperationID == "" && (path != contract.Path || operation.Method != contract.Method) {
					continue
				}
				if operation.Extensions == nil {
					operation.Extensions = make(map[string]any)
				}
				operation.Extensions["x-groot-errors"] = slices.Clone(contract.Errors)
				if err := annotateFaultResponses(api, operation, contract.Errors); err != nil {
					return err
				}
			}
		}
	}
	if len(tools) > 0 || len(toolOperations) > 0 {
		rt.MCP.AddReceivingMiddleware(func(next mcp.MethodHandler) mcp.MethodHandler {
			return func(ctx context.Context, method string, req mcp.Request) (mcp.Result, error) {
				result, err := next(ctx, method, req)
				if method != "tools/list" || err != nil {
					return result, err
				}
				list, ok := result.(*mcp.ListToolsResult)
				if !ok || list == nil {
					return result, err
				}
				projected := *list
				projected.Tools = slices.Clone(list.Tools)
				for index, tool := range projected.Tools {
					failures := tools[tool.Name]
					if len(failures) == 0 && len(toolOperations) > 0 {
						if id, ok := tool.Meta[operationMetadata].(string); ok {
							failures = toolOperations[id]
						}
					}
					if len(failures) == 0 {
						continue
					}
					copy := *tool
					copy.Meta = maps.Clone(tool.Meta)
					if copy.Meta == nil {
						copy.Meta = make(mcp.Meta)
					}
					copy.Meta["groot.dev/errors"] = failures
					projected.Tools[index] = &copy
				}
				return &projected, nil
			}
		})
	}
	return nil
}

func annotateFaultResponses(api *huma.OpenAPI, operation *huma.Operation, failures []fault.PublicContract) error {
	byStatus := make(map[int][]fault.PublicContract)
	for _, failure := range failures {
		byStatus[failure.Status] = append(byStatus[failure.Status], failure)
	}
	for status, entries := range byStatus {
		preserveOriginal := status == http.StatusBadRequest || status == http.StatusServiceUnavailable
		var variants []*huma.Schema
		var detailedCodes []any
		for _, failure := range entries {
			if len(failure.Details) == 0 {
				preserveOriginal = true
				continue
			}
			if !fault.ValidDetails(failure.Details) {
				return errors.New("invalid generated fault details")
			}
			variants = append(variants, detailedFaultSchema(failure))
			detailedCodes = append(detailedCodes, failure.Code)
		}
		if len(variants) == 0 {
			continue
		}
		key := strconv.Itoa(status)
		response, err := faultResponse(api, operation.Responses[key], status)
		if err != nil {
			return err
		}
		media := huma.MediaType{}
		if existing := response.Content["application/json"]; existing != nil {
			media = *existing
		}
		if preserveOriginal {
			schema := media.Schema
			if schema == nil {
				schema = api.Components.Schemas.Schema(reflect.TypeFor[httpx.PublicError](), true, "PublicError")
			}
			// Keep the native validation and access responses and the
			// response shape for codes without details.
			// A known detailed code must match its own required payload.
			generic := &huma.Schema{
				AllOf: []*huma.Schema{schema},
				Not: &huma.Schema{
					Type: "object", Required: []string{"code"},
					Properties: map[string]*huma.Schema{"code": {Enum: detailedCodes}},
				},
			}
			variants = append(variants, generic)
		}
		media.Schema = variants[0]
		if len(variants) > 1 {
			media.Schema = &huma.Schema{OneOf: variants}
		}
		response.Content["application/json"] = &media
		if operation.Responses == nil {
			operation.Responses = make(map[string]*huma.Response)
		}
		operation.Responses[key] = response
	}
	return nil
}

func detailedFaultSchema(failure fault.PublicContract) *huma.Schema {
	details := make(map[string]*huma.Schema, len(failure.Details))
	for field, kind := range failure.Details {
		details[field] = &huma.Schema{Type: kind}
	}
	return &huma.Schema{
		Type: "object", Required: []string{"code", "message", "details"}, AdditionalProperties: false,
		Properties: map[string]*huma.Schema{
			"code":    {Type: "string", Const: failure.Code},
			"message": {Type: "string"},
			"details": {
				Type: "object", Properties: details,
				Required: slices.Sorted(maps.Keys(details)), AdditionalProperties: false,
			},
		},
	}
}

func faultResponse(api *huma.OpenAPI, original *huma.Response, status int) (*huma.Response, error) {
	response := huma.Response{Description: http.StatusText(status)}
	if original != nil {
		// Responses can be reused across operations. Resolve a local component
		// before copying it so the detail schema applies only to this operation.
		seen := make(map[string]bool)
		for original.Ref != "" {
			name, local := strings.CutPrefix(original.Ref, "#/components/responses/")
			if !local || seen[name] || api.Components == nil || api.Components.Responses[name] == nil {
				return nil, errors.New("could not resolve native response for generated fault details")
			}
			seen[name] = true
			original = api.Components.Responses[name]
		}
		response = *original
		response.Content = maps.Clone(original.Content)
	}
	if response.Content == nil {
		response.Content = make(map[string]*huma.MediaType)
	}
	return &response, nil
}

func operations(item *huma.PathItem) []*huma.Operation {
	return []*huma.Operation{item.Get, item.Put, item.Post, item.Delete, item.Options, item.Head, item.Patch, item.Trace}
}
