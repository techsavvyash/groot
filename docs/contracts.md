---
title: "07 · Contracts and telemetry"
---

# Contracts, errors and telemetry

A feature owns its inbound operations and their wire contracts. Generate a service and separate HTTP and MCP registrations, then inspect what each host exposes.

```sh
groot generate service shipping/quote
groot generate http shipping/estimate --uses Quote
groot generate mcp shipping/estimate --uses Quote
groot wire
groot check
groot routes --json
groot openapi --json
groot mcp tools --json
groot contracts export
groot contracts check
groot build
```

`groot routes` retains symbolic addresses. `groot routes --env test --json`, `groot openapi --env test --json` and `groot mcp tools --env test --json` resolve supported startup configuration for the selected environment. Contract export writes `api/openapi.json` and `api/mcp.json`. Tracking either file enables drift checking for both files. Review and commit the pair when contract changes are intentional. Current exports are also included in `dist/contracts` during a build.

Go contract export compiles and runs registration code with inert dependencies. Treat the project and its registration code as trusted and keep registration free of side effects. TypeScript export reads supported native declarations with the TypeScript compiler and uses the installed runtime to build the contract. Neither path starts a listener or requires a working database. Unsupported dynamic declarations fail the check. The [contract acceptance test](https://github.com/techsavvyash/groot/blob/main/tests/acceptance/contracts_test.go) compares exports with live discovery and checks drift.

## Typed HTTP and MCP operations

Go registrations use the typed Huma and MCP SDK adapters. Their DTOs and declared errors belong to the inbound adapter. See the [Go HTTP fixture](https://github.com/techsavvyash/groot/blob/main/tests/acceptance/testdata/typed/http.go) and [MCP fixture](https://github.com/techsavvyash/groot/blob/main/tests/acceptance/testdata/typed/mcp.go).

TypeScript handlers export native Effect schemas and a handler. `Input`, `Output` and `Metadata` are separate for each transport. This example follows the [tested HTTP fixture](https://github.com/techsavvyash/groot/blob/main/tests/acceptance/testdata/typed/http.ts).

```ts
import { Effect, Schema as S } from "effect"
import type * as Context from "effect/Context"
import type { Quote } from "../../../ports/inbound/quote.js"

const Code = S.String.check(S.isMinLength(3))
const Line = S.Struct({ sku: Code, zone: S.Literals(["city", "remote"]) })
export const Input = S.Struct({ items: S.Array(Line) })
export const Output = S.Struct({ receipt: S.Struct({ sku: S.String, count: S.Number }) })
export const Metadata = { method: "POST", path: "/v2/rates", summary: "Price a shipment" } as const
export const declaredErrors: readonly string[] = []

export function handle(quote: Context.Service.Shape<typeof Quote>, input: typeof Input.Type) {
  return Effect.map(quote.execute(input.items[0]?.sku ?? "empty"), sku => ({
    receipt: { sku, count: input.items.length },
  }))
}
```

The companion MCP handler can choose its own schemas and `toolName`. The [typed acceptance test](https://github.com/techsavvyash/groot/blob/main/tests/acceptance/typed_test.go) runs both transports and compares the live contracts with the exported documents. Generated GET and DELETE handlers use query input. POST, PUT and PATCH use a request body.

A TypeScript metadata path or tool name can be a literal, a public startup string key, or a concatenation. This metadata uses a `shipping.prefix` setting declared as a non-sensitive startup string.

```ts
export const Metadata = {
  method: "POST",
  path: { concat: [{ config: "shipping.prefix" }, "/quote"] },
} as const
```

The runtime resolves addresses before provider acquisition and checks their syntax and uniqueness. Use [configuration](configuration.md) to declare the setting and supply environment-specific values. Keep secrets and reloadable settings out of public addresses.

### JSON inputs

[Books Preview](books-preview.md) shows how to keep a stricter request contract across both hosts. Use `httpx.JSONInt64` on a Go HTTP field to accept integer-valued JSON numbers in decimal and exponent notation. The preview DTO checks its exact wire keys locally. Other Huma applications in the process keep their own casing behavior.

For an Effect payload, `strictInput: true` rejects unknown fields. Set `validationStatus: 422` to distinguish input schema errors from malformed JSON (400), large requests (413) and unsupported media types (415). Application JSON and vendor `+json` types are accepted. On HTTP, MCP over HTTP and MCP over stdio, the adapter checks original number tokens for `Schema.Int` fields. A value such as `1.2e1` is exactly 12. A value such as `12.00000000000000001` fails before the handler runs, even when JavaScript would round it to 12.

The check follows declared object fields, optional properties, array items and unambiguous tuple positions up to 32 levels deep. Unions, suspended recursive schemas, index signatures and ambiguous tuple positions use the native decoder. Floats and strings retain their declared handling. For interoperability, send integer literals within the safe range. The [Go transport tests](https://github.com/techsavvyash/groot/blob/main/runtimes/go/nested_integer_test.go) and [Effect transport tests](https://github.com/techsavvyash/groot/blob/main/runtimes/typescript/test/json-integers.test.ts) include nested payloads.

## Public failures

A catalog entry defines a stable code, a safe message, an HTTP status and the information a client may receive. The handler chooses which entries each operation can expose. This keeps storage errors, private causes and undeclared failures out of public responses.

Run these commands in a service with an `invoices` module. The first definition creates the catalog if needed. With an existing native catalog, Groot adds entries and preserves your messages. In Effect, keep the entries in a literal `Fault.catalog([...])` array so the generator can verify codes and tags before appending a declaration.

```sh
groot generate error invoices/missing --kind not_found
groot generate error invoices/duplicate --kind conflict
groot generate error invoices/stale-version --kind precondition_failed
groot generate error invoices/discount-limit --kind invalid --detail limit:integer
groot generate error invoices/store-unavailable --kind unavailable
groot wire
groot inspect errors --json
```

| Kind | HTTP | Example | MCP outcome |
| --- | --- | --- | --- |
| `invalid` | 400 | Discount above the permitted limit | Rejected |
| `not_found` | 404 | Invoice missing | Rejected |
| `conflict` | 409 | Invoice number already assigned | Rejected |
| `precondition_failed` | 412 | The supplied version no longer matches | Rejected |
| `unavailable` | 503 | Plan store temporarily unavailable | Failed |

### Return a discount limit

Here the limit is a whole percentage. The client can use the number directly without parsing the message.

```json
{
  "code": "invoices.discount_limit",
  "message": "Discount limit",
  "details": { "limit": 15 }
}
```

**Go.** The generator creates `inbound.ErrDiscountLimit` and binds it in `internal/invoices/errors.go`. Inside the failure branch of an HTTP handler, attach the limit from the application result. Keep the sentinel and its business data in ordinary Go types until the adapter maps them.

```go
failure := fault.WithDetails(inbound.ErrDiscountLimit, map[string]any{
    "limit": limit,
})
return nil, httpx.Public(ctx, failure, inbound.ErrDiscountLimit)
```

Include `Errors: []int{400}` on the Huma operation. For a handler that can also report a missing invoice, include both 400 and 404, and list `inbound.ErrMissing` in `httpx.Public` alongside the discount sentinel. `GRT504` checks for a declared failure with no matching HTTP status. Use `mcpx.Public(ctx, failure, inbound.ErrDiscountLimit)` to construct the tool result in an MCP handler.

**Effect TypeScript.** The generator writes a tagged error under `src/modules/invoices/errors` with a required, typed `details` object. Import the class in the inbound adapter and list the code on the operation. If the adapter defines `Metadata.declaredErrors`, put the code there.

```ts
import { Effect } from "effect"
import { DiscountLimit } from "../../../errors/discount-limit.js"

export const declaredErrors = ["invoices.discount_limit"] as const

const rejectDiscount = (limit: number) =>
  Effect.fail(new DiscountLimit({ details: { limit } }))
```

Use `return yield* rejectDiscount(limit)` inside the handler’s `Effect.gen`. Return the tagged failure directly or wrap it as a cause. Groot copies only the values declared in the catalog.

### Review the contract

Repeat `--detail name:type` to declare up to 16 keys. Use `integer` for safe whole numbers, `number` for finite numbers, `boolean` for flags and `string` for text up to 512 UTF-8 bytes without control characters. Each name starts with a lowercase ASCII letter, followed by letters, digits or underscores, up to 64 characters total.

When a code declares details, every declared field is required. A missing, extra or mistyped field produces the generic failure. Codes without a detail schema retain the original `{code, message}` body. Unknown or undeclared errors also use a generic HTTP 500 or an MCP tool failure.

Run `groot wire`, `groot contracts export` and `groot contracts check` after editing handlers. OpenAPI describes the JSON response for each status and lists the catalog entries under `x-groot-errors`. The MCP catalog uses `groot.dev/errors`. A live tool error includes `_meta["groot.dev/code"]` and, when declared, `_meta["groot.dev/details"]`. An [IR diff](queries.md) flags changes to a published detail shape as breaking.

## Validation fields

Form clients can associate an invalid input with a declared field, including an array element. For example, an incorrect price in the first item can produce this response.

```json
{
  "code": "groot.invalid_request",
  "message": "Invalid request",
  "fields": [
    { "path": "items[0].price", "message": "Invalid value" }
  ]
}
```

HTTP uses `fields` on validation errors. MCP returns `isError: true` with `groot.invalid_request` and `_meta["groot.dev/fields"]`. A non-object MCP argument envelope remains a protocol error. The paths are sorted, deduplicated and limited to 32 entries. Malformed JSON, unknown keys and errors without a safe declared path can omit the list. Show a form-level message in that case.

Groot never copies submitted values, arbitrary property names or validator diagnostics into these fields. Keep public messages and declared details suitable for every intended caller. The [Go transport tests](https://github.com/techsavvyash/groot/blob/main/runtimes/go/public_faults_test.go) and [Effect host tests](https://github.com/techsavvyash/groot/blob/main/runtimes/typescript/test/host.test.ts) exercise the wire format and redaction.

## Operation telemetry

The hosts finish a `groot.operation` span and record one `groot.operation.duration` histogram observation in seconds when an operation completes. You can inspect both definitions with `groot inspect --full --json` under `telemetry`. Attributes include `transport`, `operation.id` and `outcome`. Unsuccessful operations can add a bounded `error.code`. Failures also use `error.type` and an error span status. A retry inside the operation contributes to its final result. Detail values, validation paths, request bodies, credentials and raw error messages stay out of metric labels and public span attributes.

Go applications can provide OpenTelemetry providers on their native `groot.Application`. The application creates and owns the providers.

```go
var Application = groot.Application{
    Name: "shipping",
    Modules: groot.Modules(shipping.Module),
    Transports: Transports,
    Telemetry: telemetry.Options{
        MeterProvider: meters,
        TracerProvider: traces,
    },
}
```

Import `telemetry` from `github.com/techsavvyash/groot/runtimes/go/telemetry` and supply `meters` and `traces` from the application's OpenTelemetry setup. The runtime uses the providers' flush hooks during shutdown. The [Go telemetry acceptance fixture](https://github.com/techsavvyash/groot/blob/main/tests/acceptance/testdata/go_telemetry.txt) shows a test exporter.

TypeScript applications can install an optional Effect OpenTelemetry layer and pass it through their editable application declaration. The application supplies its processors and readers.

```ts
import * as NodeSdk from "@effect/opentelemetry/NodeSdk"
import { Groot } from "@groot/typescript-runtime"
import { spanProcessor, metricReader } from "./telemetry-exporters.js"
import { Transports } from "./transports.js"
import { Module as ShippingModule } from "../modules/shipping/module.js"

const telemetry = NodeSdk.layer(() => ({
  resource: { serviceName: "shipping" },
  spanProcessor,
  metricReader,
}))

export const Application = Groot.application({
  name: "shipping",
  modules: [ShippingModule],
  transports: Transports,
  telemetry,
})
```

Install the OpenTelemetry packages required by the chosen exporters in the application. The default generated application does not need an exporter. The [TypeScript telemetry tests](https://github.com/techsavvyash/groot/blob/main/runtimes/typescript/test/telemetry.test.ts) use in-memory exporters and cover retries and interruption. The [generated application test](https://github.com/techsavvyash/groot/blob/main/backends/typescript/test/scaffold.test.ts) exercises HTTP, MCP, invalid input and shutdown flush.

## Follow a workflow into storage

Wrap an adapter or a decorator at the composition boundary when a workflow step needs its own span. Keep these calls out of the domain and application service. Supply stable declaration IDs from the [application model](ir-v2.md). A declaration alone never starts a span.

For Go, pass the returned context to the next operation. The named return lets each completion callback observe the returned error.

```go
func saveReceipt(ctx context.Context, save func(context.Context) error) (err error) {
    ctx, finishStep := telemetry.StartStep(ctx, "workflow:orders/place", "step:place/save")
    defer func() { finishStep(err) }()

    ctx, finishWrite := telemetry.StartStorage(ctx, "storage:orders/receipts", "write")
    defer func() { finishWrite(err) }()
    return save(ctx)
}
```

For Effect, wrap the existing SQL or memory adapter Effect. Its success, error and required service types carry through.

```ts
import { Telemetry } from "@groot/typescript-runtime"
import type { Effect } from "effect"

export const saveReceipt = <A, E, R>(save: Effect.Effect<A, E, R>) =>
  Telemetry.withStep(
    "workflow:orders/place",
    "step:place/save",
    Telemetry.withStorage("storage:orders/receipts", "write", save)
  )
```

The trace contains `groot.operation` → `groot.workflow.step` → `groot.storage`. Only the operation records a duration histogram observation. The step adds `workflow.id` and `step.id`. The store adds `storage.id` and `storage.action`, either `read` or `write`. Both include the outcome. With no active parent or a malformed identifier, the business call still runs without a child span.

Keep these identifiers constant. Never interpolate request IDs or customer data. The helpers check ID syntax and a 160-character limit. Groot leaves SQL and failure text off its child spans. Review any separate driver or database instrumentation before exporting it. See the [Go](https://github.com/techsavvyash/groot/blob/main/runtimes/go/telemetry/boundaries_test.go) and [Effect](https://github.com/techsavvyash/groot/blob/main/runtimes/typescript/test/telemetry.test.ts) exporter tests.

## Checks and evidence

`groot check --json` reports source and contract diagnostics for automation. `groot check`, `groot build`, `groot run` and `groot dev` apply the relevant checks before starting or packaging a service. Direct language toolchain commands bypass CLI checks. Review [architecture rules](architecture.md), [generation](generation.md) and the [implementation checklist](implementation.md) for the supported boundaries and remaining limitations.

[Hosting](hosting.md) · [Configuration](configuration.md) · [Implementation evidence](implementation.md)
