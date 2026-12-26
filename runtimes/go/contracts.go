package groot

import (
	"context"
	"encoding/json"
	"errors"
	"maps"
	"slices"

	"github.com/danielgtaylor/huma/v2"
	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/techsavvyash/groot/runtimes/go/fault"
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
		for path, item := range rt.HTTP.OpenAPI().Paths {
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

func operations(item *huma.PathItem) []*huma.Operation {
	return []*huma.Operation{item.Get, item.Put, item.Post, item.Delete, item.Options, item.Head, item.Patch, item.Trace}
}
