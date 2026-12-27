// Package mcpx adapts application faults to MCP tool failures.
package mcpx

import (
	"context"
	"errors"
	"sync"

	"github.com/modelcontextprotocol/go-sdk/jsonrpc"
	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/techsavvyash/groot/runtimes/go/fault"
	"github.com/techsavvyash/groot/runtimes/go/transport"
)

const (
	CodeKey    = "groot.dev/code"
	DetailsKey = "groot.dev/details"
	FieldsKey  = "groot.dev/fields"
)

func failure(code, message string) *mcp.CallToolResult {
	return &mcp.CallToolResult{IsError: true, Meta: mcp.Meta{CodeKey: code}, Content: []mcp.Content{&mcp.TextContent{Text: message}}}
}

func Public(ctx context.Context, err error, allowed ...error) *mcp.CallToolResult {
	d := fault.Resolve(ctx, err, allowed...)
	result := catalogFailure(d)
	if selected, ok := ctx.Value(selectionKey{}).(*selections); ok {
		selected.remember(result, d)
	}
	return result
}

type selectionKey struct{}

type selections struct {
	mu      sync.Mutex
	results map[*mcp.CallToolResult]fault.Definition
}

func (s *selections) remember(result *mcp.CallToolResult, definition fault.Definition) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.results == nil {
		s.results = make(map[*mcp.CallToolResult]fault.Definition)
	}
	s.results[result] = definition
}

func (s *selections) lookup(result *mcp.CallToolResult) (fault.Definition, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	definition, ok := s.results[result]
	return definition, ok
}

func catalogFailure(d fault.Definition) *mcp.CallToolResult {
	result := failure(d.Code, d.Message)
	if details := d.PublicDetails(); len(details) > 0 {
		result.Meta[DetailsKey] = details
	}
	return result
}

// Guard also covers SDK validation and ordinary Go errors that the SDK
// translates into error results containing the raw cause.
func Guard(r *fault.Registry) mcp.Middleware {
	return func(next mcp.MethodHandler) mcp.MethodHandler {
		return func(ctx context.Context, method string, req mcp.Request) (result mcp.Result, err error) {
			var selected selections
			if method == "tools/call" {
				ctx = context.WithValue(ctx, selectionKey{}, &selected)
				defer func() {
					if recover() != nil {
						result, err = failure("groot.internal", "Internal error"), nil
					}
				}()
			}
			result, err = next(r.WithContext(ctx), method, req)
			if method != "tools/call" {
				return result, err
			}
			if err != nil {
				code := int64(jsonrpc.CodeInternalError)
				var rpc *jsonrpc.Error
				if errors.As(err, &rpc) {
					code = rpc.Code
				}
				return nil, &jsonrpc.Error{Code: code, Message: "Tool call failed"}
			}
			if tr, ok := result.(*mcp.CallToolResult); ok && tr.IsError {
				if definition, ok := selected.lookup(tr); ok {
					return catalogFailure(definition), nil
				}
				return failure("groot.tool_failed", "Check the arguments or retry later"), nil
			}
			return result, nil
		}
	}
}

// Transport declares the native MCP host.
func Transport() transport.Declaration { return transport.MCP() }

// InvalidInput returns a safe validation failure without request values.
func InvalidInput(fields ...fault.FieldIssue) *mcp.CallToolResult {
	result := failure("groot.invalid_request", "Invalid request")
	if len(fields) > 0 {
		result.Meta[FieldsKey] = fields
	}
	return result
}

// AccessFailure returns a protocol-safe denial carrying a bounded reason code.
func AccessFailure(code, message string) *mcp.CallToolResult { return failure(code, message) }
