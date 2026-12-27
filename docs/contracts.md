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

Generate a module catalog and explicit error definitions when an operation needs public failures.

```sh
groot generate errors shipping
groot generate error shipping/invalid-order --kind invalid
groot generate error shipping/store-unavailable --kind unavailable
groot inspect errors --json
```

The Go catalog binds sentinels to codes and safe messages. A handler explicitly exposes a failure with `httpx.Public` or `mcpx.Public`. The TypeScript generator creates tagged errors and a module `Fault.catalog`. A handler lists its permitted codes in `declaredErrors` or in `Metadata.declaredErrors`. Catalog entries alone do not publish a failure for every operation. Unknown and undeclared failures use a generic fallback.

| Condition | HTTP | MCP outcome |
| --- | --- | --- |
| Invalid input | Validation response | Invalid argument objects return `isError` and `groot.invalid_request`. A non-object `arguments` value is a protocol error. |
| Declared invalid fault | 400 with declared safe code and message | Rejected tool result |
| Declared unavailable fault | 503 with declared safe code and message | Failed tool result |
| Unexpected or undeclared fault | 500 with a generic message | Generic tool failure |
| Access denied | 403 with `groot.forbidden` | Hidden from discovery and denied on direct call |

Catalog metadata appears in OpenAPI as `x-groot-errors` and in MCP tool metadata as `groot.dev/errors`. Keep public messages safe and avoid returning driver errors or credentials. The [Go fault registry tests](https://github.com/techsavvyash/groot/blob/main/runtimes/go/fault/fault_test.go) and [TypeScript host tests](https://github.com/techsavvyash/groot/blob/main/runtimes/typescript/test/host.test.ts) cover classification and redaction.

## Operation telemetry

The hosts finish a `groot.operation` span and record one `groot.operation.duration` histogram observation in seconds when an operation completes. You can inspect both definitions with `groot inspect --full --json` under `telemetry`. Attributes include `transport`, `operation.id` and `outcome`. Unsuccessful operations can add a bounded `error.code`. Failures also use `error.type` and an error span status. A retry inside the operation contributes to its final result. Request bodies, credentials and raw error messages do not belong in metric labels or public span attributes.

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
