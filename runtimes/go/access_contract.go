package groot

import (
	"context"
	"maps"
	"slices"

	"github.com/danielgtaylor/huma/v2"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

const contractBearer = "GrootBearer"
const contractSession = "GrootSession"

// AccessContract is the non-secret projection used by the isolated exporter.
// The application and its identity provider are never started during export.
type AccessContract struct {
	PublicOperations []string
	CookieName       string
	ResourceMetadata string
}

func anonymousContract() map[string]string {
	return map[string]string{"scheme": "none", "authorization": "public", "discovery": "public"}
}

func publicAccessContract() map[string]string {
	return map[string]string{"scheme": "bearer", "authorization": "operation", "discovery": "authorized"}
}

// AnnotateAccess documents application policy for exported native contracts.
// It installs no authenticator and evaluates no authorization decisions.
func AnnotateAccess(rt *Runtime) {
	contract := AccessContract{CookieName: rt.access.CookieName()}
	if resource := rt.access.MCPResource(); resource != nil {
		contract.ResourceMetadata = resource.MetadataURL()
	}
	annotateAccess(rt, contract, rt.access.Public)
}

// AnnotateAccessContract describes the reviewed bootstrap configuration.
func AnnotateAccessContract(rt *Runtime, contract AccessContract) {
	public := make(map[string]bool)
	for _, id := range contract.PublicOperations {
		public[id] = true
	}
	annotateAccess(rt, contract, func(operations ...string) bool {
		for _, id := range operations {
			if !public[id] {
				return false
			}
		}
		return len(operations) > 0
	})
}

func annotateAccess(rt *Runtime, contract AccessContract, public func(...string) bool) {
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
	if contract.CookieName != "" {
		spec.Components.SecuritySchemes[contractSession] = &huma.SecurityScheme{Type: "apiKey", In: "cookie", Name: contract.CookieName}
		spec.Security = append(spec.Security, map[string][]string{contractSession: {}})
	}
	if spec.Extensions == nil {
		spec.Extensions = make(map[string]any)
	}
	spec.Extensions["x-groot-access"] = publicAccessContract()
	spec.OnAddOperation = append(spec.OnAddOperation, func(_ *huma.OpenAPI, op *huma.Operation) {
		annotateOperationAccess(op, public(explicitOperations(op.Metadata)...), contract.CookieName != "")
	})
	for _, item := range spec.Paths {
		for _, op := range operations(item) {
			if op != nil {
				annotateOperationAccess(op, public(explicitOperations(op.Metadata)...), contract.CookieName != "")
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
				description := publicAccessContract()
				if public(explicitOperations(tool.Meta)...) {
					description = anonymousContract()
				} else if contract.ResourceMetadata != "" {
					description["resourceMetadata"] = contract.ResourceMetadata
				}
				copy.Meta["groot.dev/access"] = description
				projected.Tools[index] = &copy
			}
			return &projected, nil
		}
	})
}

func annotateOperationAccess(operation *huma.Operation, public, cookie bool) {
	if public {
		// An empty slice overrides the document's default security. Preserve
		// additional native checks such as an application-defined webhook signature.
		if operation.Security == nil {
			operation.Security = []map[string][]string{}
		}
		if operation.Extensions == nil {
			operation.Extensions = map[string]any{}
		}
		operation.Extensions["x-groot-access"] = anonymousContract()
		return
	}
	original := operation.Security
	if len(original) == 0 {
		original = []map[string][]string{{}}
	}
	operation.Security = nil
	for _, requirement := range original {
		// Application credentials must accompany every native requirement.
		combined := maps.Clone(requirement)
		if combined == nil {
			combined = map[string][]string{}
		}
		if cookie {
			alternate := maps.Clone(combined)
			alternate[contractSession] = []string{}
			combined[contractBearer] = []string{}
			operation.Security = append(operation.Security, combined, alternate)
		} else {
			combined[contractBearer] = []string{}
			operation.Security = append(operation.Security, combined)
		}
	}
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
