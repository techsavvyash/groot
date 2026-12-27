package groot

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"regexp"
	"strings"
	"time"

	"github.com/danielgtaylor/huma/v2"
	"github.com/google/jsonschema-go/jsonschema"
	"github.com/modelcontextprotocol/go-sdk/jsonrpc"
	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/techsavvyash/groot/runtimes/go/access"
	"github.com/techsavvyash/groot/runtimes/go/fault"
	"github.com/techsavvyash/groot/runtimes/go/httpx"
	"github.com/techsavvyash/groot/runtimes/go/mcpx"
	"github.com/techsavvyash/groot/runtimes/go/telemetry"
)

const operationMetadata = "groot.dev/operationId"
const usesMetadata = "groot.dev/uses"

var operationIDPattern = regexp.MustCompile(`^operation:[A-Za-z0-9_-]+(/[A-Za-z0-9_.-]+)+$`)
var idPart = regexp.MustCompile(`[^a-z0-9_-]+`)

func operationID(metadata map[string]any, service, native string) string {
	if id, ok := metadata[operationMetadata].(string); ok && len(id) <= 160 && operationIDPattern.MatchString(id) {
		return id
	}
	feature := idPart.ReplaceAllString(strings.ToLower(service), "-")
	slug := idPart.ReplaceAllString(strings.ToLower(native), "-")
	if feature == "" {
		feature = "service"
	}
	if slug == "" || len(slug) > 100 {
		return "operation:" + feature + "/unknown"
	}
	if prefix, rest, ok := strings.Cut(slug, "_"); ok && prefix != "" && rest != "" {
		feature = prefix
		slug = strings.ReplaceAll(rest, "_", "-")
	}
	return "operation:" + feature + "/" + slug
}

type nativeHTTPContext = huma.Context

type observedHTTPContext struct {
	nativeHTTPContext
	status *int
}

func (ctx *observedHTTPContext) SetStatus(status int) {
	*ctx.status = status
	ctx.nativeHTTPContext.SetStatus(status)
}

func (ctx *observedHTTPContext) Status() int { return *ctx.status }

func (ctx *observedHTTPContext) WithContext(context context.Context) huma.Context {
	return &observedHTTPContext{nativeHTTPContext: huma.WithContext(ctx.nativeHTTPContext, context), status: ctx.status}
}

func (ctx *observedHTTPContext) Unwrap() huma.Context { return ctx.nativeHTTPContext }

func observeHTTP(api huma.API, name string, registry *fault.Registry, recorder *telemetry.Recorder, policy *access.Policy) {
	api.UseMiddleware(func(ctx huma.Context, next func(huma.Context)) {
		operation := ctx.Operation()
		if operation == nil {
			next(ctx)
			return
		}
		context, code := fault.CaptureCode(ctx.Context())
		id := operationID(operation.Metadata, name, operation.OperationID)
		context, finish := recorder.Start(context, "http", id)
		wrapped := &observedHTTPContext{nativeHTTPContext: huma.WithContext(ctx, context), status: new(int)}
		defer func() {
			if recover() != nil {
				if wrapped.Status() == 0 {
					_ = huma.WriteErr(api, wrapped, http.StatusInternalServerError, "Internal error")
				}
				finish(telemetry.Failed, "groot.internal")
				return
			}
			status := wrapped.Status()
			switch {
			case status < 400:
				finish(telemetry.Succeeded, "")
			case status < 500:
				kind := "groot.invalid_request"
				if observed := code(); observed == "groot.forbidden" || observed == "groot.unauthenticated" {
					kind = observed
				}
				if candidate, ok := registry.Lookup(code()); ok && candidate.Kind.Status() == status {
					kind = candidate.Code
				}
				finish(telemetry.Rejected, kind)
			default:
				kind := "groot.internal"
				if code() == "groot.access_unavailable" {
					kind = "groot.access_unavailable"
				}
				if candidate, ok := registry.Lookup(code()); ok && candidate.Kind.Status() == status {
					kind = candidate.Code
				}
				finish(telemetry.Failed, kind)
			}
		}()
		decision := access.Forbidden
		if !policy.HasPublicOperations() || len(explicitOperations(operation.Metadata)) > 0 {
			decision = authorizeOperations(context, id, requiredOperations(operation.Metadata))
		}
		if decision != access.Allow {
			status, kind, message := decision.Public()
			fault.ObserveCode(context, kind)
			wrapped.SetHeader("Content-Type", "application/json")
			if decision == access.Unauthenticated {
				wrapped.SetHeader("WWW-Authenticate", "Bearer")
			}
			wrapped.SetStatus(status)
			_ = json.NewEncoder(wrapped.BodyWriter()).Encode(httpx.PublicError{Status: status, Code: kind, Message: message})
			return
		}
		next(wrapped)
	})
}

type toolCatalog func() map[string]toolObservation

func (tools toolCatalog) hasPublic(policy *access.Policy) bool {
	if !policy.HasPublicOperations() {
		return false
	}
	for _, tool := range tools() {
		if policy.Public(tool.explicit...) {
			return true
		}
	}
	return false
}

type toolObservation struct {
	explicit []string
	id       string
	uses     []string
	input    *toolInputValidator
}

// Only a permission denial hides a tool. Authentication and provider
// failures invalidate the discovery response instead of returning a partial list.
func discoveryFailure(decision access.Decision) (*mcp.ListToolsResult, error) {
	if decision == access.Forbidden || decision == access.InsufficientScope {
		return &mcp.ListToolsResult{Tools: []*mcp.Tool{}}, nil
	}
	_, _, message := decision.Public()
	code := int64(jsonrpc.CodeInvalidRequest)
	if decision == access.Unavailable {
		code = jsonrpc.CodeInternalError
	}
	return nil, &jsonrpc.Error{Code: code, Message: message}
}

func observeMCP(descriptors toolCatalog, name string, registry *fault.Registry, recorder *telemetry.Recorder, policy *access.Policy, stdio bool) mcp.Middleware {
	return func(next mcp.MethodHandler) mcp.MethodHandler {
		guarded := mcpx.Guard(registry)(next)
		return func(ctx context.Context, method string, request mcp.Request) (mcp.Result, error) {
			if access.IsAnonymous(ctx) {
				switch method {
				case "initialize", "notifications/initialized", "ping", "tools/list", "tools/call", "notifications/cancelled":
				default:
					return nil, &jsonrpc.Error{Code: jsonrpc.CodeInvalidRequest, Message: "Authentication required"}
				}
			}
			if method != "tools/call" && method != "tools/list" {
				return guarded(ctx, method, request)
			}
			if ctx.Value(internalToolDiscovery{}) != nil {
				return guarded(ctx, method, request)
			}
			if policy != nil {
				if stdio && method == "tools/call" && policy.HasPublicOperations() {
					if call, ok := request.(*mcp.CallToolRequest); ok && call != nil && call.Params != nil && policy.Public(descriptors()[call.Params.Name].explicit...) {
						ctx = policy.Anonymous(ctx)
					}
				}
				if _, verified := access.PrincipalFrom(ctx); !verified && !access.IsAnonymous(ctx) {
					if !stdio {
						return nil, &jsonrpc.Error{Code: jsonrpc.CodeInvalidRequest, Message: "Authentication required"}
					}
					verified, decision := policy.Verify(ctx, access.Credentials{Transport: "mcp-stdio"})
					if decision == access.Unauthenticated && descriptors.hasPublic(policy) {
						verified, decision = policy.Anonymous(ctx), access.Allow
					}
					if decision != access.Allow {
						_, code, message := decision.Public()
						if method == "tools/call" {
							return mcpx.AccessFailure(code, message), nil
						}
						return discoveryFailure(decision)
					}
					ctx = verified
				}
			}
			if method == "tools/list" {
				result, err := guarded(ctx, method, request)
				if policy == nil || err != nil {
					return result, err
				}
				list, ok := result.(*mcp.ListToolsResult)
				if !ok || list == nil {
					return result, nil
				}
				projected := *list
				projected.Tools = make([]*mcp.Tool, 0, len(list.Tools))
				for _, tool := range list.Tools {
					if policy.HasPublicOperations() {
						targets := explicitOperations(tool.Meta)
						if len(targets) == 0 || (access.IsAnonymous(ctx) && !policy.Public(targets...)) {
							continue
						}
					}
					id := operationID(tool.Meta, name, tool.Name)
					switch decision := authorizeOperations(ctx, id, requiredOperations(tool.Meta)); decision {
					case access.Allow:
						projected.Tools = append(projected.Tools, tool)
					case access.Forbidden, access.InsufficientScope:
						continue
					default:
						return discoveryFailure(decision)
					}
				}
				return &projected, nil
			}
			call, ok := request.(*mcp.CallToolRequest)
			details := toolObservation{id: operationID(nil, name, "")}
			knownTool := false
			if ok && call != nil && call.Params != nil {
				if known, exists := descriptors()[call.Params.Name]; exists {
					details = known
					knownTool = true
				}
			}
			ctx, finish := recorder.Start(ctx, "mcp", details.id)
			var arguments []byte
			if knownTool {
				arguments = bytes.TrimSpace(call.Params.Arguments)
			}
			if !knownTool || len(arguments) != 0 && arguments[0] != '{' {
				finish(telemetry.Rejected, "groot.invalid_request")
				return nil, &jsonrpc.Error{Code: jsonrpc.CodeInvalidParams, Message: "Tool call failed"}
			}
			if access.IsAnonymous(ctx) && !policy.Public(details.explicit...) {
				_, code, message := access.Unauthenticated.Public()
				finish(telemetry.Rejected, code)
				return mcpx.AccessFailure(code, message), nil
			}
			// No authenticated fallback name may inherit an @public exemption.
			if policy.HasPublicOperations() && len(details.explicit) == 0 {
				_, code, message := access.Forbidden.Public()
				finish(telemetry.Rejected, code)
				return mcpx.AccessFailure(code, message), nil
			}
			if policy.Public(details.explicit...) && !access.IsAnonymous(ctx) {
				ctx = policy.Anonymous(ctx)
			}
			if decision := authorizeOperations(ctx, details.id, details.uses); decision != access.Allow {
				_, code, message := decision.Public()
				outcome := telemetry.Rejected
				if decision == access.Unavailable {
					outcome = telemetry.Failed
				}
				finish(outcome, code)
				return mcpx.AccessFailure(code, message), nil
			}
			if details.input != nil {
				if valid, fields := details.input.validate(arguments); !valid {
					finish(telemetry.Rejected, "groot.invalid_request")
					return mcpx.InvalidInput(fields...), nil
				}
			}
			result, err := guarded(ctx, method, request)
			if err != nil {
				var protocol *jsonrpc.Error
				if errors.As(err, &protocol) && protocol.Code == jsonrpc.CodeInvalidParams {
					finish(telemetry.Rejected, "groot.invalid_request")
				} else {
					finish(telemetry.Failed, "groot.internal")
				}
				return result, err
			}
			if response, ok := result.(*mcp.CallToolResult); ok && response.IsError {
				code, _ := response.Meta[mcpx.CodeKey].(string)
				if entry, known := registry.Lookup(code); known {
					outcome := telemetry.Failed
					if entry.Kind.Status() < 500 {
						outcome = telemetry.Rejected
					}
					finish(outcome, entry.Code)
					return result, nil
				}

				if code != "groot.tool_failed" {
					code = "groot.internal"
				}
				finish(telemetry.Failed, code)
				return result, nil
			}
			finish(telemetry.Succeeded, "")
			return result, nil
		}
	}
}

type internalToolDiscovery struct{}

func toolObservations(server *mcp.Server, name string) map[string]toolObservation {
	result := make(map[string]toolObservation)
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	ctx = context.WithValue(ctx, internalToolDiscovery{}, true)
	clientTransport, serverTransport := mcp.NewInMemoryTransports()
	connection, err := server.Connect(ctx, serverTransport, nil)
	if err != nil {
		return result
	}
	defer connection.Close()
	client := mcp.NewClient(&mcp.Implementation{Name: "groot-operation-catalog", Version: "1"}, nil)
	session, err := client.Connect(ctx, clientTransport, nil)
	if err != nil {
		return result
	}
	defer session.Close()
	for tool, err := range session.Tools(ctx, nil) {
		if err != nil {
			break
		}
		descriptor := toolObservation{explicit: explicitOperations(tool.Meta), id: operationID(tool.Meta, name, tool.Name), uses: requiredOperations(tool.Meta)}
		if raw, err := json.Marshal(tool.InputSchema); err == nil {
			var schema jsonschema.Schema
			if err := json.Unmarshal(raw, &schema); err == nil {
				if resolved, err := schema.Resolve(nil); err == nil {
					descriptor.input = &toolInputValidator{root: resolved}
				}
			}
		}
		result[tool.Name] = descriptor
	}
	return result
}

// Fallback names are useful for diagnostics but can never grant public access.
// Refuse malformed dependency lists instead of silently dropping a check.
func explicitOperations(metadata map[string]any) []string {
	id, ok := metadata[operationMetadata].(string)
	if !ok || !operationIDPattern.MatchString(id) || len(id) > 160 {
		return nil
	}
	uses := requiredOperations(metadata)
	if value, present := metadata[usesMetadata]; present {
		switch values := value.(type) {
		case []string:
			if len(values) != len(uses) {
				return nil
			}
		case []any:
			if len(values) != len(uses) {
				return nil
			}
		default:
			return nil
		}
	}
	return append([]string{id}, uses...)
}

func requiredOperations(metadata map[string]any) []string {
	var values []string
	switch raw := metadata[usesMetadata].(type) {
	case []string:
		values = raw
	case []any:
		for _, item := range raw {
			if name, ok := item.(string); ok {
				values = append(values, name)
			}
		}
	}
	var result []string
	for _, name := range values {
		if len(name) <= 160 && operationIDPattern.MatchString(name) {
			result = append(result, name)
		}
	}
	return result
}
func authorizeOperations(ctx context.Context, operation string, uses []string) access.Decision {
	if decision := access.Check(ctx, operation); decision != access.Allow {
		return decision
	}
	seen := map[string]bool{operation: true}
	for _, required := range uses {
		if seen[required] {
			continue
		}
		seen[required] = true
		if decision := access.Check(ctx, required); decision != access.Allow {
			return decision
		}
	}
	return access.Allow
}
