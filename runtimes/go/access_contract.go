package groot

import (
	"context"
	"maps"
	"slices"

	"github.com/danielgtaylor/huma/v2"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

const contractBearer = "GrootBearer"

func publicAccessContract() map[string]string {
	return map[string]string{"scheme": "bearer", "authorization": "operation", "discovery": "authorized"}
}

// AnnotateAccess documents application policy for exported native contracts.
// It installs no authenticator and evaluates no authorization decisions.
func AnnotateAccess(rt *Runtime) {
	spec := rt.HTTP.OpenAPI()
	if spec.Components == nil {
		spec.Components = &huma.Components{}
	}
	if spec.Components.SecuritySchemes == nil {
		spec.Components.SecuritySchemes = map[string]*huma.SecurityScheme{}
	}
	spec.Components.SecuritySchemes[contractBearer] = &huma.SecurityScheme{
		Type: "http", Scheme: "bearer", Description: "Credentials evaluated by the application access policy",
	}
	spec.Security = []map[string][]string{{contractBearer: {}}}
	if spec.Extensions == nil {
		spec.Extensions = make(map[string]any)
	}
	spec.Extensions["x-groot-access"] = publicAccessContract()
	spec.OnAddOperation = append(spec.OnAddOperation, func(_ *huma.OpenAPI, op *huma.Operation) {
		annotateOperationAccess(op)
	})
	for _, item := range spec.Paths {
		for _, op := range operations(item) {
			if op != nil {
				annotateOperationAccess(op)
			}
		}
	}
	rt.MCP.AddReceivingMiddleware(func(next mcp.MethodHandler) mcp.MethodHandler {
		return func(ctx context.Context, method string, req mcp.Request) (mcp.Result, error) {
			result, err := next(ctx, method, req)
			list, ok := result.(*mcp.ListToolsResult)
			if err != nil || method != "tools/list" || !ok || list == nil {
				return result, err
			}
			projected := *list
			projected.Tools = slices.Clone(list.Tools)
			for index, tool := range projected.Tools {
				copy := *tool
				copy.Meta = maps.Clone(tool.Meta)
				if copy.Meta == nil {
					copy.Meta = make(mcp.Meta)
				}
				copy.Meta["groot.dev/access"] = publicAccessContract()
				projected.Tools[index] = &copy
			}
			return &projected, nil
		}
	})
}

func annotateOperationAccess(operation *huma.Operation) {
	// The runtime admits every operation through the application policy even
	// when a Huma handler supplies its own downstream security metadata.
	security := make([]map[string][]string, len(operation.Security))
	for index, requirement := range operation.Security {
		combined := maps.Clone(requirement)
		if combined == nil {
			combined = make(map[string][]string)
		}
		combined[contractBearer] = []string{}
		security[index] = combined
	}
	if len(security) == 0 {
		security = []map[string][]string{{contractBearer: {}}}
	}
	operation.Security = security
	if operation.Responses == nil {
		operation.Responses = make(map[string]*huma.Response)
	}
	for status, description := range map[string]string{
		"401": "Authentication required", "403": "Access denied", "503": "Access verification unavailable",
	} {
		if operation.Responses[status] != nil {
			continue
		}
		operation.Responses[status] = &huma.Response{
			Description: description,
			Content: map[string]*huma.MediaType{"application/json": {
				Schema: &huma.Schema{
					Type: "object", Required: []string{"code", "message"},
					Properties: map[string]*huma.Schema{"code": {Type: "string"}, "message": {Type: "string"}},
				},
			}},
		}
	}
}
