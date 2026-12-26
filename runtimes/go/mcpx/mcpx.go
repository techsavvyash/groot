// Package mcpx adapts application faults to MCP tool failures.
package mcpx

import (
	"context"
	"errors"

	"github.com/modelcontextprotocol/go-sdk/jsonrpc"
	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/techsavvyash/groot/runtimes/go/fault"
	"github.com/techsavvyash/groot/runtimes/go/transport"
)

const CodeKey = "groot.dev/code"

func failure(code, message string) *mcp.CallToolResult {
	return &mcp.CallToolResult{IsError: true, Meta: mcp.Meta{CodeKey: code}, Content: []mcp.Content{&mcp.TextContent{Text: message}}}
}

func Public(ctx context.Context, err error, allowed ...error) *mcp.CallToolResult {
	d := fault.Resolve(ctx, err, allowed...)
	return failure(d.Code, d.Message)
}

// Guard also covers SDK validation and ordinary Go errors that the SDK
// translates into error results containing the raw cause.
func Guard(r *fault.Registry) mcp.Middleware {
	return func(next mcp.MethodHandler) mcp.MethodHandler {
		return func(ctx context.Context, method string, req mcp.Request) (result mcp.Result, err error) {
			if method == "tools/call" {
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
				code, _ := tr.Meta[CodeKey].(string)
				if d, ok := r.Lookup(code); ok {
					return failure(code, d.Message), nil
				}
				if code == "groot.internal" {
					return failure(code, "Internal error"), nil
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
func InvalidInput() *mcp.CallToolResult { return failure("groot.invalid_request", "Invalid request") }

// AccessFailure returns a protocol-safe denial carrying a bounded reason code.
func AccessFailure(code, message string) *mcp.CallToolResult { return failure(code, message) }
