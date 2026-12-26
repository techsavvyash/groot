package groot

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"regexp"
	"strings"
	"sync"
	"time"

	"github.com/danielgtaylor/huma/v2"
	"github.com/google/jsonschema-go/jsonschema"
	"github.com/modelcontextprotocol/go-sdk/jsonrpc"
	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/techsavvyash/groot/runtimes/go/fault"
	"github.com/techsavvyash/groot/runtimes/go/mcpx"
	"github.com/techsavvyash/groot/runtimes/go/telemetry"
)

const operationMetadata = "groot.dev/operationId"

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

func observeHTTP(api huma.API, name string, registry *fault.Registry, recorder *telemetry.Recorder) {
	api.UseMiddleware(func(ctx huma.Context, next func(huma.Context)) {
		operation := ctx.Operation()
		if operation == nil {
			next(ctx)
			return
		}
		context, code := fault.CaptureCode(ctx.Context())
		context, finish := recorder.Start(context, "http", operationID(operation.Metadata, name, operation.OperationID))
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
				if candidate, ok := registry.Lookup(code()); ok && candidate.Kind == fault.Invalid {
					kind = candidate.Code
				}
				finish(telemetry.Rejected, kind)
			default:
				kind := "groot.internal"
				if candidate, ok := registry.Lookup(code()); ok && candidate.Kind == fault.Unavailable {
					kind = candidate.Code
				}
				finish(telemetry.Failed, kind)
			}
		}()
		next(wrapped)
	})
}

type toolObservation struct {
	id    string
	input *jsonschema.Resolved
}

func observeMCP(server *mcp.Server, name string, registry *fault.Registry, recorder *telemetry.Recorder) mcp.Middleware {
	descriptors := sync.OnceValue(func() map[string]toolObservation { return toolObservations(server, name) })
	return func(next mcp.MethodHandler) mcp.MethodHandler {
		guarded := mcpx.Guard(registry)(next)
		return func(ctx context.Context, method string, request mcp.Request) (mcp.Result, error) {
			if method != "tools/call" {
				return guarded(ctx, method, request)
			}
			call, ok := request.(*mcp.CallToolRequest)
			details := toolObservation{id: operationID(nil, name, "")}
			if ok && call != nil && call.Params != nil {
				if known, exists := descriptors()[call.Params.Name]; exists {
					details = known
				}
			}
			ctx, finish := recorder.Start(ctx, "mcp", details.id)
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
					if entry.Kind == fault.Invalid {
						outcome = telemetry.Rejected
					}
					finish(outcome, entry.Code)
					return result, nil
				}
				if code == "groot.tool_failed" && details.input != nil && call != nil && call.Params != nil && invalidToolArguments(details.input, call.Params.Arguments) {
					finish(telemetry.Rejected, "groot.invalid_request")
					return mcpx.InvalidInput(), nil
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

func toolObservations(server *mcp.Server, name string) map[string]toolObservation {
	result := make(map[string]toolObservation)
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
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
		descriptor := toolObservation{id: operationID(tool.Meta, name, tool.Name)}
		if raw, err := json.Marshal(tool.InputSchema); err == nil {
			var schema jsonschema.Schema
			if err := json.Unmarshal(raw, &schema); err == nil {
				descriptor.input, _ = schema.Resolve(nil)
			}
		}
		result[tool.Name] = descriptor
	}
	return result
}

func invalidToolArguments(schema *jsonschema.Resolved, value json.RawMessage) bool {
	args := make(map[string]any)
	if len(value) > 0 {
		if err := json.Unmarshal(value, &args); err != nil {
			return true
		}
	}
	if args == nil {
		args = make(map[string]any)
	}
	var input any = args
	return schema.ApplyDefaults(&input) != nil || schema.Validate(input) != nil
}
