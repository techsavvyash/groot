---
title: "05 · Contracts and checks"
---

# Contracts and startup checks

## Export and check the public API

From the service created in the [quickstart](quickstart.md), refresh the wiring and inspect what clients can discover.

```sh
groot wire
groot routes --json
groot routes --env test --json
groot openapi --json
groot mcp tools --json
groot contracts export
groot contracts check
groot build
```

The first `routes` command preserves symbolic paths. The second resolves them against the selected environment. OpenAPI and MCP discovery are separate documents. Export writes `api/openapi.json` and `api/mcp.json`. Review and commit both if you want contract changes to appear in code review. Tracking either file enables the drift gate on both. A missing or stale export fails `groot check --json` with `GRT401`. Review the underlying declaration and run `groot contracts export` again to accept an intentional change. The build includes current copies under `dist/contracts`.

Go compiles a temporary registration program with inert dependencies. It constructs the Huma API and lists MCP tools through the official SDK. It runs registration code, so use a trusted project. Effect loads the installed runtime and reconstructs the supported operations from static declarations. Neither path needs a listening service or a working database. Keep registration unconditional and free of side effects.

The [live acceptance test](https://github.com/techsavvyash/groot/blob/main/tests/acceptance/contracts_test.go) updates the business rule in a generated application. A public HTTP quote and a separate comparison tool both reflect that change. The test compares the exported and packaged documents with live discovery, verifies a private operation stays inaccessible and exercises the drift gate.

## Target conventions

The following design uses [Books Preview](books-preview.md) to illustrate richer contracts. Consult the [implementation checklist](implementation.md) for the evidence behind each guarantee.

## One route declaration, two outputs

Each feature owns `adapters/inbound/httpapi/routes.go`. Put method, path, operation ID, summary, handler, declared failures and any security requirements there. Both grouped methods and standalone callbacks register here. Keep DTOs and execution in operation files. Keep MCP names, descriptions and callbacks in `adapters/inbound/mcp/tools.go`. The module lists handler constructors, registration functions and its catalog. Native Wire sets live in providers.go.

Use [Huma registration](huma-experience.md) as the HTTP schema source. The CLI checks source boundaries and produces a small export command. The command registers the same typed operations against an isolated API with inert dependencies, without opening listeners or connecting to stores. This executes Go registration code. Require unconditional, side-effect-free registration. Fail on ambiguous schemas, registration panics and duplicate IDs. Verify the exported business paths against the enabled HTTP profile.

| Input | OpenAPI 3.1.1 output |
| --- | --- |
| Method, path, operation ID and summary | Path item and operation |
| Typed input | JSON body by default for POST. Explicit path, query and header bindings become parameters. Every path placeholder requires a matching required field. |
| Typed result | Success schema, default 200 JSON. Declare other statuses and content types explicitly. |
| Struct tags and validation rules | JSON names, required fields, formats, ranges and examples. Distinguish omission from nullable values. Never infer business rules by reading a method body. |
| Declared failures and middleware | Explicit status declarations plus Huma validation and internal failures. Security requirements must be documented explicitly. Catalog code enums require additional enrichment. |
| MCP tools | Use the [official SDK](mcp-experience.md) to export tools/list separately. Reject duplicate names before registration. Exclude MCP and management routes from OpenAPI. |

In Books, non-optional input fields are required. The decoder rejects unknown keys. Constraints enforced only inside Price are business errors. To advertise bounds in the schema, expose shared constants through explicit validation metadata.

- `groot openapi` writes deterministic JSON to `api/openapi.json`. Sort keys and omit timestamps. Compare [tested Huma output](books.huma.openapi.json) with the [original design fixture](books.openapi.json).
- `groot dev` refreshes wiring and OpenAPI automatically, then serves /openapi.json and interactive /docs locally. Public documentation is opt-in in production.
- `groot check` regenerates in memory, validates schema references and route uniqueness, compares committed output and fails on drift. CI can compare with a released spec separately for breaking changes.
- `groot routes` prints method, path, operation ID and source location across modules. No central handwritten route list.

Reference: [OpenAPI 3.1.1 specification](https://spec.openapis.org/oas/v3.1.1.html).

## Enforcing dependency boundaries

Use the [Go package graph](https://pkg.go.dev/cmd/go#hdr-List_packages_or_modules) plus typed syntax analysis. Check project imports by resolved path, including aliases, blank imports, generated files and indirect project dependencies. Stop at approved standard library packages so an internal implementation detail of the Go runtime cannot trigger a violation.

| Layer | Default permitted dependencies |
| --- | --- |
| domain | Same feature's domain and approved pure libraries. Start with a short standard library list such as errors, math, strings and slices. |
| ports/inbound and ports/outbound | Domain, context and approved value types. Neither direction imports the other. |
| app | Domain, outbound ports, approved application libraries and declared exports from other features |
| adapters/inbound | Inbound ports, domain values, protocol packages and approved presentation helpers. No concrete services or outbound ports. |
| adapters/outbound | Outbound ports, domain types, provider drivers and client libraries |
| module and entry point | Composition dependencies, catalog, framework and provider bindings |

Books declares public use-case failures in ports/inbound alongside the input contracts. The app can import that package for those sentinels. Module-level composition may reference both sides.

Reject domain imports of Groot, net/http, MCP, database/sql, database drivers, OTel and DI containers. Reject a helper that reintroduces these packages. Approved nonstandard dependencies need review of their dependency graph. Allow ordinary constructors and explicit parameters. A static check can establish import direction and identify known calls. It cannot prove the absence of every side effect or business rule in arbitrary Go.

```text
GRT101 internal/invoices/domain/price.go:6:2
domain → internal/shared/client → net/http
Move HTTP access to an adapter. Pass the price into the domain.
```

Diagnostics include rule, file, position, dependency chain and remediation. Provide stable sorted JSON with `groot check --json` for agent repair loops. Fail closed on an incomplete graph. Check production files under the actual build tags, GOOS and GOARCH. CI repeats supported configurations. Test-only imports are evaluated separately so external tests may use fakes without relaxing production boundaries.

The Go checker identifies clock reads and direct console I/O in domain packages by the object they refer to. An alias for `time.Now` or `fmt.Println` still triggers a diagnostic. A local method called `Now` and pure formatting with `fmt.Sprintf` pass. Supply the current time to the rule as data.

The TypeScript checker follows aliases, destructuring and re-exports of Effect execution functions. It also detects unmanaged promises and selected ambient calls such as `Date.now()` and `process.getBuiltinModule(...)` inside the core. Return the Effect to the host. Keep the runner at the entry point. Use `groot explain GRT103` to review the rule after a failure.

**Startup contract.** Run the same checks before `groot dev`, `groot run` and `groot build` start a service or release a binary. Exit nonzero on failure. A failed hot reload cannot activate the invalid revision. Require the check in CI and deploy artifacts built by that pipeline. Direct go run or go build bypasses the CLI. A previously built binary cannot inspect edits to its sources. Runtime manifest checks cover registration mismatches only.

## First-class errors and telemetry

Each module owns an errors.go catalog. Keep ordinary Go errors close to their rules and bind them once to a stable, unique code, category and safe public message. A generator can scaffold a sentinel, its catalog entry and a test with `groot generate error invoices/plan_unavailable --kind invalid`. Changing wording must preserve the code. Removing a published code requires a compatibility review.

| Code | HTTP when exposed | MCP | Result |
| --- | --- | --- | --- |
| groot.invalid_request | 400, 413, 415 or 422 | Transport-specific validation failure | rejected |
| invoices.invalid_line | 400 | Invalid input tool result | rejected |
| invoices.plan_unavailable | 400 | Unsupported plan tool result | rejected |
| invoices.plan_store_unavailable | 503 | Temporary failure tool result | failed |
| groot.internal | 500 | Generic tool failure | failed |

Check duplicate codes, duplicate sentinel bindings, missing catalog entries for exported app/domain sentinels and unknown route declarations at build time. Keep wrapped causes with %w. The boundary uses errors.Is and errors.As, resolving the outermost classified cause first. Unexpected errors receive a safe fallback. A known error omitted from an operation's declared public failures also gets the fallback and a contract diagnostic. Require the MCP tool to declare its allowed failures too. Never serialize raw driver messages.

**Example public body** — `{"code":"invoices.invalid_line","message":"Invalid quantity or unit price"}`.

Emit one custom `groot.operation.duration` histogram observation in seconds at completion of each inbound operation. Use its count for operation rates. Attributes are transport, stable operation ID, outcome and, for unsuccessful operations, a bounded catalog code. Track rejected inputs separately from infrastructure failures. Add error.type for actual failures to the metric and corresponding operation span, set failure status and record an exception at most once when appropriate. Preserve standard protocol instrumentation semantics separately. A recovered retry leaves the final operation successful. Never label metrics with raw paths, messages, customer IDs or trace IDs. Correlate restricted logs via trace ID. OTel exporters remain optional.

### Connect the Go runtime

Set `groot.Config.Telemetry` before calling `groot.New`. Import `telemetry` from `github.com/techsavvyash/groot/runtimes/go/telemetry`. Supply native OpenTelemetry providers configured by the host. Leaving either out uses the corresponding process default.

```go
cfg.Telemetry = telemetry.Options{
    MeterProvider:  meters,
    TracerProvider: traces,
}
```

A handler returns `httpx.Public(ctx, err, inbound.ErrInvalidLine)` or the corresponding `mcpx.Public` result to declare a public failure. Give the module catalog to the runtime so it can resolve that sentinel. Check `x-groot-errors` in OpenAPI and `groot.dev/errors` in MCP metadata. Wrapping a cause for internal debugging does not make its text public.

Use `transport`, `operation.id` and `outcome` to group the duration histogram. A non-successful completion can carry `error.code`. Only failures get `error.type` and error span status. A custom `Sink` receives the same completion and must return promptly. The host flushes providers with a `ForceFlush` hook at shutdown. Keep ownership of provider shutdown in the code that initialized the providers.

[TestOperationTelemetry](https://github.com/techsavvyash/groot/blob/main/runtimes/go/observe_test.go) sends ten HTTP and MCP calls through a real host and inspects in-memory spans and histogram counts. See the [OpenTelemetry guidance on recording errors](https://opentelemetry.io/docs/specs/semconv/general/recording-errors/) for related conventions.

## Storage providers

Books reads allowed payment counts through outbound.PlanStore. Both HTTP and MCP use the same bound provider. The memory adapter returns a copy. A PostgreSQL adapter could select enabled counts in order. A document or key-value adapter could read a versioned settings record. Each implementation maps storage data into the same sorted, unique, positive list.

Select exactly one binding per interface in the composition root. For example, replace `memory.NewPlans` and its binding with `postgres.NewPlans` and `wire.Bind(new(outbound.PlanStore), new(*postgres.Plans))` and supply the connection pool provider. Validate configuration, initialize only selected clients and close them on shutdown. A failed read must never silently restore default plans.

Before replacing a provider, run the same conformance suite for ordering, no duplicates, isolated snapshots, empty configuration, cancellation and provider outages. Test real persistence separately. Add a write port only when an operation needs it. Invoice issuance would also require a transaction and outbox design. This preview needs neither.

---

[Design overview](index.md) · [Previous chapter](wiring.md) · [Next chapter](wire-experience.md)
