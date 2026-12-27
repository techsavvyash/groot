---
title: "B · Huma and OpenAPI study"
---

# HTTP and OpenAPI with Huma

> This appendix records the original library experiment. For commands that work with the installed CLI, see the [quickstart](quickstart.md) and [feature generation](generation.md).

**Recommendation** — use native [Huma operations](https://huma.rocks/features/operations/) on Go's http.ServeMux through humago. Wire constructs typed handlers. Huma registers them, validates requests and derives the HTTP contract. Groot supplies project conventions, catalog mapping, application lifecycle and CLI checks. The experiment required no fork.

[Open the generated Books OpenAPI document](books.huma.openapi.json) · [Read the full Books application](books-preview.md) · [Compare the original hand-designed target](books.openapi.json)

See the [combined HTTP and MCP router tests](mcp-experience.md#huma-chi-or-fiber) for the follow-up comparison with Chi and Fiber.

## What a developer does

The command names below describe the proposed Groot CLI. The tests used Go's toolchain, Wire and Huma directly.

1. Run `groot generate http invoices/preview`. Select the existing inbound.Previewer port. The scaffold adds a registration in adapters/inbound/httpapi/routes.go, a typed operation file and a test. Reuse an existing handler when its dependencies fit.
2. Edit the operation summary, path and request and response types. Supply examples and input constraints. Project the application result into the response body.
3. Run `groot dev`. Review /docs and exercise POST /v1/invoices/preview. Retrieve /openapi.json or /openapi.yaml from the same registration.
4. Run `groot openapi` to save the contract and `groot check` to compare it in CI. Review a change to a public schema in the same diff as its Go change.

The developer never maintains a second YAML route list. A domain change that preserves the public shape needs no schema edit. Huma cannot infer a business rule from the method body.

## The surface a developer sees

The [Books HTTP files](books-preview.md#3-expose-http) show both a method and a standalone handler. The native typed callback has the shape `func(context.Context, *Input) (*Output, error)`. Huma's outer structs describe the HTTP interaction. Their Body fields carry the JSON. Request metadata stays outside the body.

For a future read operation a single input could describe three sources.

```go
type GetInvoiceInput struct {
    ID string  `path:"id" doc:"Invoice ID"`
    Limit int  `query:"limit" minimum:"1" default:"10"`
    Client string `header:"X-Client"`
}
```

In a separate probe, all three appeared as OpenAPI parameters. An omitted limit became 10. A zero limit returned 422. An unknown query parameter was accepted by default. Document any stricter query policy separately from JSON body validation.

Use explicit operation IDs. They are stable client and telemetry identifiers. Keep descriptions and examples near the public types. Use distinctive schema names across modules. Reserve field tags for protocol validation. A discount threshold or permissions check remains inside the application. Where schema constraints mirror a domain bound, test the same boundary through HTTP and the domain to catch drift.

## Hosting and documentation

The essential setup from the experiment, with the variable names expanded, is below.

```go
mux := http.NewServeMux()
cfg := huma.DefaultConfig("Books Preview", "1.0.0")
cfg.OpenAPI.OpenAPI = "3.1.1"
cfg.CreateHooks = nil
cfg.SchemasPath = ""
api := humago.New(mux, cfg)
handler.Register(api)
httpapi.RegisterPlans(api, plans)
```

Huma v2.41.0 [defaults](https://github.com/danielgtaylor/huma/blob/v2.41.0/defaults.go) selected OpenAPI 3.1.0 and added a $schema field to response bodies. The experiment explicitly selected 3.1.1, suppressed the schema-link hook and disabled schema routes to retain the original Books response shape. Clearing CreateHooks removes every default creation hook. Apply the setting before adding project hooks and test it on upgrades.

For production, set DocsPath, OpenAPIPath and SchemasPath to empty strings before creating the API, unless the service enables an authenticated docs surface. The local /docs HTML referenced Stoplight Elements assets on unpkg.com. Offline or restricted deployments need a locally served renderer. The HTTP tests fetched the HTML and specs. They did not render the browser UI.

### Export without infrastructure

[Huma's OpenAPI model](https://huma.rocks/features/openapi-generation/) is populated when Go registers operations. An export can serialize `api.OpenAPI()` with json.MarshalIndent. No socket is necessary.

The experiment registered a nil handler receiver and a nil PlanLister on an isolated, unserved mux. Neither registration read its dependencies. The resulting spec matched the live Wire-built graph. For Groot, generate an export command using the same registration functions and explicit inert test doubles. Keep registration side-effect free. Never serve the export mux. Treat an unexpected call to a dependency during registration as an export failure.

This executes compiled Go registration code, including imported package initialization. It is not static source inspection. Avoid I/O in init functions. Use a subprocess with no deployment credentials and the same build configuration as the service. Fail closed on registration panics and report the offending feature. The architecture checker still handles package boundaries and source locations. No second schema engine is needed.

## Error handling and observability

A default 500 response in the isolated probe included the synthetic private error message. Validation errors sometimes contained the submitted value. Both matter for a service handling business records.

The tested configuration used [Huma's custom error hooks](https://huma.rocks/features/response-errors/) and a StatusError with a non-serialized HTTP status plus public code and message fields. It mapped known application errors using errors.Is. The error catalog in Groot should supply those mappings. Unknown causes and body contents stay out of responses. Do not forward arbitrary provider errors as public Huma status errors.

| Input or failure | Observed status | Proposed public code |
| --- | --- | --- |
| Missing or malformed JSON body | 400 | groot.invalid_request |
| Oversized request body | 413 | groot.invalid_request |
| Unsupported media type | 415 | groot.invalid_request |
| Missing required field, unexpected JSON key, zero, fractional or null quantity | 422 | groot.invalid_request |
| Valid wire shape rejected by the pricing rule | 400 by explicit mapping | invoices.invalid_line |
| Wrapped storage outage | 503 | invoices.plan_store_unavailable |
| Unexpected error | 500 | groot.internal |

The [generated schema](books.huma.openapi.json) correctly describes PublicError and the statuses. It does not restrict the code string to each operation's allowed values. The original [target fixture](books.openapi.json) includes these enums. If Groot keeps this requirement, add catalog metadata to the registered operation, then specialize its error schemas before either serving or exporting them. Never mutate a shared error schema for one route. Verify enum parity in CI. This enrichment remains unimplemented.

The tested huma.NewError hook is package-global. Configure it once before registration. Never change it per request, tenant or concurrent test. Libraries embedded in a host that already owns this hook need an explicit compatibility decision. A request-scoped mapper can still handle business errors. Centralizing the hook sacrifices detailed field errors in this example. A safe improvement is allowlisted field paths and validation categories with no raw values.

In the middleware probe both a validation rejection and a handler failure exposed the operation ID. Record duration and outcome once around each [Huma operation](https://huma.rocks/features/middleware/). Use outer net/http instrumentation for unmatched requests and avoid double counting. The probe did not export OTel data.

## Test results

The temporary module reused the Books domain, ports, application, memory store and native Wire sets. It used the real humago router and net/http/httptest. No database, MCP server or Groot runtime was involved.

| Go | Huma | GoForj Wire | Result |
| --- | --- | --- | --- |
| 1.24.3 | [v2.36.0](https://github.com/danielgtaylor/huma/blob/v2.36.0/go.mod) | v1.2.0 | Passed |
| 1.25.0 | [v2.39.0](https://github.com/danielgtaylor/huma/blob/v2.39.0/go.mod) | v1.4.0 | Passed |
| 1.26.10 | [v2.41.0](https://github.com/danielgtaylor/huma/blob/v2.41.0/go.mod) | v1.4.0 | Passed |

All three produced byte-identical JSON for this two-route example. The document passed openapi-spec-validator. The most recent combination also verified the saved document against the served JSON, tested the oversized, fractional and null cases, and confirmed that the standard ServeMux adapter required no external router in the built dependency graph. These are compatibility observations for this example only.

- Wire generated a shared Previewer consumer and exposed PlanLister to the standalone registration function. Both operations returned the expected Books data.
- POSTing 12 units at 10000 paise returned 120000 subtotal, 6000 discount and 114000 total. GET returned payment counts 1 and 3.
- Invalid body cases exercised Huma's actual request decoder. A fake store failure produced a safe 503. A synthetic unexpected failure produced a redacted 500 with the custom hook.
- Default /docs, /openapi.json and /openapi.yaml returned 200. With documentation disabled those paths and the tested schema path returned 404.
- Duplicate operation IDs and duplicate method/path combinations triggered registration panics on v2.41.0. Groot should surface these as preflight diagnostics before opening a listener.

## Adoption decision

Huma's [MIT license](https://github.com/danielgtaylor/huma/blob/v2.41.0/LICENSE.md) and supported registration and error APIs fit the dependency policy. No source changes were necessary. Choose a pinned version after settling the Go baseline and checking available patch releases. The latest tested combination requires a Go upgrade. The Go 1.25 line remains feasible with the tested older release.

Before freezing the public contract, test several modules with same-named DTOs, authentication and security declarations, request cancellation, concurrent redaction, schema compatibility checks and the catalog enum enrichment. Keep HTTP documentation independent of MCP tool discovery.

---

[Design overview](documentation.md) · [Previous chapter](wire-experience.md) · [Next chapter](mcp-experience.md)
