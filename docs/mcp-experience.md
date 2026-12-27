---
title: "C · MCP and routing study"
---

# Books with the official Go MCP SDK

> This appendix records the original library experiment. For commands that work with the installed CLI, see the [quickstart](quickstart.md) and [feature generation](generation.md).

**Recommendation** — use [the official SDK](https://pkg.go.dev/github.com/modelcontextprotocol/go-sdk/mcp@v1.9.1) directly for tools and transports. Keep Huma on Go's http.ServeMux for the HTTP API. Mount the SDK at /mcp alongside it. Wire constructs one application graph. No library fork was needed.

[Books handler files](books-preview.md#4-compose-two-services-in-mcp) · [Captured tools/list result](books.mcp.tools.json) · [Captured tools/call result](books.mcp.result.json)

## The change a developer makes

A seller asks “How much would 12 notebooks at ₹100 each cost, split into three payments?” HTTP already exposes a price preview and the available plan counts. One MCP tool can answer in one call by using the same Previewer and PlanSplitter ports.

1. Run the proposed `groot generate mcp invoices/preview-plan`. Select the two existing inbound ports. The generator inserts a handler constructor in module.go when needed, creates the tool registration and a focused test. No existing service or HTTP method needs an edit.
2. Review the public name, description and annotations in adapters/inbound/mcp/tools.go. Define the input and output in preview_plan.go. Use package mcptools to avoid a collision with the SDK import.
3. Call Previewer.Calculate, then PlanSplitter.Split with the request context. The tool assembles the answer. The application owns discounts, payment eligibility and rounding.
4. Run the proposed `groot dev`. Connect an MCP client to /mcp. For local subprocess clients, select stdio instead. Test with the SDK's in-memory transport in CI.
5. Use the proposed `groot mcp tools` to inspect the generated contract. Export a canonical snapshot of tool names, descriptions, annotations and schemas for review. Exclude volatile envelope fields. Always check for duplicates before registration.

For each tool use the generic package function mcp.AddTool. The lower-level Server.AddTool method leaves decoding, schema work and validation to the author. See the [SDK server guide](https://github.com/modelcontextprotocol/go-sdk/blob/v1.9.1/docs/server.md#tools).

## What the developer gets

| Concern | Huma HTTP | Official MCP SDK |
| --- | --- | --- |
| Register | huma.Register with an operation | mcp.AddTool with a tool |
| Typed callback | Context, input pointer → output pointer and error | Context, request, input → optional result metadata, typed output and error |
| Contract discovery | OpenAPI paths and components | tools/list with inputSchema and outputSchema |
| Field descriptions | doc tags | jsonschema tags |
| Result | JSON response body | structuredContent and a JSON text fallback |
| Failure | HTTP status and safe JSON body | Tool failure with isError, or a JSON-RPC error for a protocol failure |

The request used in all clients was `{"units":12,"price_paise":10000,"payments":3}`. The structured answer was `{"instalments_paise":[38000,38000,38000],"total_paise":114000}`. The HTTP price was identical. One generated call supplied app.Preview to both handlers. One app.Plans supplied both the standalone HTTP listing route and the MCP split operation.

The output snapshot is the serialized SDK result, without the JSON-RPC envelope. The tool list includes protocol metadata. The SDK clients negotiated protocol 2026-07-28 in the main experiment. Client versions can affect envelope fields.

### What schema inference covers

The inferred object requires all three integer fields and rejects extra properties. Descriptions such as “1 to 100000” remain text. Zero units reached the domain and returned invoices.invalid_line. A separate explicit JSON Schema minimum of 1 rejected zero before the handler. Map fixed numeric constraints into an explicit schema when they must appear in discovery. Keep variable plan availability in the application. Never advertise a fixed enum for store-dependent counts.

The generated instalments schema permits an array or null because the Go field is a slice. Decide whether to tighten that public contract with an explicit output schema. An intentionally invalid output caused a client-visible failure in the probe. Validate both the output schema and real successful results.

## Host setup

The following abbreviated Go uses native APIs. The fixture accepted local test traffic only. Authentication and endpoint policy are still required for a deployed service.

```go
server := mcp.NewServer(&mcp.Implementation{
    Name: "books", Version: "1.0.0",
}, nil)
deps.Tools.Register(server)

endpoint := mcp.NewStreamableHTTPHandler(
    func(*http.Request) *mcp.Server { return server },
    &mcp.StreamableHTTPOptions{Stateless: true, JSONResponse: true},
)
mux.Handle("/mcp", endpoint)
```

The Huma API and the MCP endpoint share a listener and application dependencies. Register /mcp directly with the router, outside Huma's OpenAPI operations. Existing REST clients still see only the two Books endpoints. Mount identity middleware around the endpoint, propagate a verified actor into the application, and enforce access there. The local read-only example has no identity integration. ReadOnlyHint describes intent to clients and confers no authorization.

A local process mode instead runs `server.Run(ctx, &mcp.StdioTransport{})`. Reserve stdout for protocol traffic and send diagnostics to stderr. A separate stdio process owns its own graph. For the preview tool, stateless HTTP needs no durable session. Revisit that decision before adding subscriptions, server-initiated requests or resumable streams. See the [SDK transport guide](https://github.com/modelcontextprotocol/go-sdk/blob/v1.9.1/docs/protocol.md#transports).

### Huma, Chi or Fiber?

Huma handles the HTTP contract and can run on [several routers](https://huma.rocks/features/bring-your-own-router/). The same Books handlers, Wire graph, Huma configuration and official MCP client were used for all three.

| Host | Mount Huma | Mount MCP | Result |
| --- | --- | --- | --- |
| Go http.ServeMux | humago.New | mux.Handle | Passed |
| Chi v5.5.0 | humachi.New | router.Handle | Passed |
| Fiber v3.7.0 | humafiber.New | app.All with adaptor.HTTPHandler | Passed |

Each host served a real loopback HTTP request, the same OpenAPI content, and MCP discovery and invocation. Repeated with JSONResponse true and false. These were short stateless calls. No measurements of SSE flush timing, long-lived streams, throughput, proxy behavior or client disconnects were made.

**Default to Huma with ServeMux.** It supports both endpoints directly. Select [Chi](https://github.com/go-chi/chi) if a project needs grouped routers, nested middleware or has an existing Chi stack. [Fiber's adapter](https://docs.gofiber.io/middleware/adaptor/) adds a translation step for net/http handlers. Validate streaming, cancellation and authentication propagation before supporting Fiber as a default. A router choice alone does not supply the Books OpenAPI contract.

## Failure, observability and safety

| Probe | Observed through the official client |
| --- | --- |
| Missing field, extra key or wrong type | Tool result with isError set. The typed handler is bypassed on invalid schema. |
| Unsupported two-payment plan | Safe tool error with invoices.plan_unavailable in _meta |
| Wrapped synthetic storage failure | Safe tool error with invoices.plan_store_unavailable and no private cause |
| Plain handler error | The SDK sent its message as tool error text |
| Unknown tool | Client error from the protocol layer |
| Invalid typed output against explicit schema | Client error reporting output validation failure |
| Duplicate tool name | Second registration replaced the first. Only one tool remained. |
| Client cancellation | In-memory blocking handler received cancellation via its context. |

The custom error mapper returned a CallToolResult with IsError true, safe text and an application code under the illustrative _meta key groot.dev/code. The key is a proposal. Do not depend on clients displaying metadata. Keep the text actionable independently. An ordinary handler error and a malformed input both exposed synthetic private values without redaction. A tested receiving middleware replaced unrecognized tool errors with a generic failure and reconstructed known ones from approved codes. This loses specific input diagnostics. A future mapping can add safe field names. Separately handle protocol errors, which bypass that result-only guard, without erasing their JSON-RPC codes.

Use Server.AddReceivingMiddleware for bounded operation telemetry. Count a tools/call with IsError as unsuccessful even when the Go error is nil. Observe both protocol failures and tool results. The probe saw seven incoming invocations including malformed arguments and an unknown tool. Use only registered tool names as labels. Keep raw requests and sensitive values out of logs. No OTel exporter was run.

The CLI must reject duplicate names before executing registrations. Inspecting the final tools/list cannot detect replacement. For export, use a fresh in-memory server with the same registration functions, inert dependencies and fixed identity settings. Enumerate every page via ClientSession.Tools. Compare snapshots across enabled profiles. Keep this separate from the Huma OpenAPI export.

## Reproduction outline and limits

- The isolated module reused the Books application, inbound and outbound interfaces, storage adapter, Huma operations and Wire providers. Wire generated real calls to both handler constructors. The live probe used a local mapper in place of the proposed mcpx.Public helper.
- Go 1.26.10, Wire v1.4.0, Huma v2.41.0 and SDK v1.9.1 passed the main tests. The SDK client discovered and called the same tool over in-memory connections, an actual stdio subprocess and Streamable HTTP. The JSON-mode client result and discovery were compared across all transports.
- A smaller compatibility test with Go 1.25.0, Wire v1.4.0, Huma v2.39.0 and SDK v1.9.1 also generated wiring and returned 114000 through Streamable HTTP. The [SDK's go.mod](https://github.com/modelcontextprotocol/go-sdk/blob/v1.9.1/go.mod) requires Go 1.25. No Go 1.24 support is claimed for this pin.
- The SDK has a [license transition notice](https://github.com/modelcontextprotocol/go-sdk/blob/v1.9.1/LICENSE). Preserve applicable notices and check the selected release before redistribution. No fork was needed.
- Still open for production evaluation are authenticated multi-user sessions, authorization-aware discovery, output-error redaction, long-lived streaming, concurrency under load and clients outside the official Go SDK. Resources and prompts were outside this tool-focused experiment.

---

[Design overview](documentation.md) · [Previous chapter](huma-experience.md) · [Next chapter](developer-api.md)
