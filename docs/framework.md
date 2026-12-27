---
title: "E · Early workflow proposal"
---

# Building a service with Groot

> For current decisions on declarations and shared instances, see [Modules and providers](providers.md). This chapter preserves the earlier design and examples.

Design proposal · First milestone

[Walk through the proposed Go API](developer-api.md) before reviewing these mechanics.

Groot should remove the decisions that repeat across Go projects. Developers choose business capabilities and public contracts. The framework provides a predictable place to put each piece and assembles the runnable application. The NestJS inspiration is the workflow of declaring a module, supplying services and adding controllers.

## 1. What a project looks like

A **microservice** is the runnable application. A **module** groups related capabilities inside it. An **application service** is an ordinary Go value that implements business operations. A **controller** translates a transport interaction into calls to those operations. A **provider** describes how to construct a dependency.

Proposed layout after adding a shipping quote and a comparison tool, omitting test files for brevity.

```text
shipping/
  go.mod
  AGENTS.md                         short project conventions and verification commands
  cmd/service/
    main.go                         stable runtime entry point
    wire_gen.go                     generated constructor calls
    startup_gen.go                  generated registration
  internal/
    shipping/
      module.go                     imports, exports, catalog and handlers
      providers.go                  native Wire provider set
      app/
        quote.go                    price a shipment
        estimate.go                 estimate delivery time
      domain/
        rate.go                      shared pricing rule, once needed
      adapters/inbound/
        httpapi/quote.go             HTTP route, input mapping and response
        mcp/compare.go               tool schema, orchestration and result
```

Start with one root module named after the project. A fresh project includes a health route and MCP initialization with an empty tool list. No sample pricing code, database, broker, identity provider or placeholder repositories are required. Create domain, ports, adapters and presenter packages only when they have content. Small response mappings stay with the handler.

## 2. Proposed CLI contract

These commands are design examples. Resource paths follow `module/name`.

| Command | Effect |
| --- | --- |
| `groot new shipping` | Create a buildable Go module, root feature, runtime entry point, tests and project guide. Accept a Go module path override. |
| `groot generate module tracking` | Create a feature and register it with the application. |
| `groot generate service shipping/quote` | Create a constructor, service, unit test and provider declaration. Expose nothing publicly. |
| `groot generate service shipping/estimate` | Add a second independently testable service in the same module. |
| `groot generate http shipping/quote` | Add an HTTP controller, route declaration and handler test. |
| `groot generate mcp shipping/compare` | Add a tool controller, input schema, registration and tool test. |
| `groot wire` | Rebuild the application graph and emit deterministic, formatted Go wiring. |
| `groot dev` | Refresh wiring, validate configuration and run the selected transports locally. |
| `groot check` | Report stale wiring, broken dependencies, conflicting registrations and forbidden imports without changing files. |

Generators accept a preview mode, show the files they will change, and reject collisions before writing. They insert constructor references into the appropriate module list once, preserving existing entries. Subsequent wiring reads the list without editing it. Preserve user edits and refuse ambiguous changes. Repeating a command must never duplicate registrations. Developers can also add a constructor and declaration by hand. A clean checkout builds with standard Go tooling using committed generated files.

## 3. Dependency injection

**Required** — generate ordinary Go constructor calls ahead of time. See the [backend evaluation and fork policy](wiring.md#decision-and-scope). A module declares constructors, interfaces bound to their implementations, controllers, imported modules and exported capabilities. Constructor parameters specify dependencies. The application root lists modules and transport hosts. Groot owns the assembly process.

For example, the shipping module provides a quote service and an estimate service. The HTTP controller asks for the quote service. The MCP controller asks for both services. The resulting graph shares one quote instance.

```mermaid
flowchart LR
  Q[Quote service] --> H[HTTP quote controller]
  Q --> M[MCP compare controller]
  E[Estimate service] --> M
  H --> A[HTTP host]
  M --> B[MCP host]
```

Arrows show a dependency being supplied to a consumer. They do not indicate source imports.

### Resolution rules

1. Resolve the selected modules and transports. Providers are private by default. Consumers in other modules can depend only on explicit exports. Module imports form an acyclic graph.
2. Resolve constructor parameters by Go type. Require an explicit binding for an interface. Reject ambiguous matches. Use distinct named types for configuration values that share a primitive type.
3. Report a missing dependency with its full path, such as “MCP Compare → Quote → RatePolicy has no binding in shipping”. Detect cycles and duplicate route or tool names before serving requests.
4. Generate direct constructor calls in dependency order. Support construction errors. Build only the graph reachable from enabled controllers and declared startup hooks. Share each provider once per application instance. Concurrent use must be safe.
5. Keep request data, identity, deadlines and transaction handles out of application singletons. Pass them per call. Tests can invoke constructors with fakes without a running container.
6. Initialize dependencies before listeners. On partial startup failure unwind initialized resources in reverse order. On shutdown stop intake, drain active calls within a deadline, then release resources in reverse order.

The compiler checks generated calls. The extra cost is keeping generated files synchronized, so development and generation commands refresh them automatically and CI checks for drift. Business code uses ordinary constructors without container lookups.

## 4. HTTP and MCP are independent surfaces

| | HTTP | MCP |
| --- | --- | --- |
| Public interaction | POST /quotes | compare_shipping_options |
| Input | Parcel weight and delivery option | Parcel weight for both options |
| Calls | Quote for a single option | Quote and Estimate for each requested option |
| Presentation | A priced quote in the HTTP response schema | Structured choices with cost and arrival estimates |
| Failure behavior | Invalid input maps to a client error | Invalid weight fails the comparison with a tool error |

The HTTP handler never calls the MCP handler or vice versa. No automatic one-to-one projection of methods into routes or tools. A service may be internal, exposed on one transport, or shared among many.

**Where composition belongs.** A controller can call multiple services to assemble a client-specific view. If “best option” depends on a business policy, put the selection rule in the application or domain. If several writes must succeed together, introduce one application operation owning the transaction. A controller must never approximate atomicity by making independent writes in sequence.

**Per invocation.** The host applies protocol limits, establishes request context and resolves identity where required. The controller maps input, calls authorized operations, then presents a result. Each service enforces the permissions relevant to its operation. A tool combining two calls cannot gain access through the first call to data restricted by the second. Map errors separately for HTTP status, MCP protocol errors and tool execution failures.

**Local defaults proposed for review.** Run HTTP and MCP over a loopback listener on distinct paths, with the MCP endpoint at /mcp. Allow HTTP-only, MCP-only and combined modes. Add an MCP stdio mode for local process clients, with logs on stderr. Keep domain operations private until registered. Require an explicit access policy before exposing business operations beyond local development.

## 5. Adding another transport

A transport package supplies a registration mechanism, configuration, invocation context mapping, startup and shutdown hooks, and transport-specific error handling. It can own a listener or mount on a shared host. A controller receives typed services by constructor injection. The framework has no universal request or response format.

To add a queue consumer later, register its host, declare a consumer controller in a module and bind a message type. Decode a message, establish the execution identity, invoke the service, then decide acknowledgement or retry. The quote service and existing controllers remain unchanged. A third-party transport should require no changes to Groot core.

## 6. Storage ports and adapters

[Books Preview](books-preview.md) introduces a read-only store. The [contract proposal](contracts.md) specifies storage binding, route ownership, observable errors, automatic OpenAPI and startup enforcement for the first milestone.

The first example computes prices entirely in memory from supplied facts. When persistence becomes necessary, define a narrow interface where the application needs it. For example, a rate lookup might require exactly one applicable rate for a destination and effective date. Declare how it handles missing and overlapping rates.

A PostgreSQL, DynamoDB or MongoDB adapter can satisfy that interface using its own record structs, keys and mapping. Bind the selected implementation in the module and supply its configuration. Keep driver types, query syntax and database tags out of the service. Verify each adapter with the same behavior tests before switching. Migrating existing data remains a separate operational task.

A swap is safe only when the replacement upholds the required consistency, ordering and concurrency guarantees. If it cannot, surface the mismatch during design. Avoid a universal database interface that silently weakens the business contract.

## 7. Workflow for developers and coding agents

Keep the generated project guide short. It should point to the module declaration, explain where each kind of change goes, identify generated files, and list focused checks. The module declaration serves as a local index of capabilities. Predictable file names let an agent inspect a single feature without loading the whole repository.

| Change | Expected human-authored edits |
| --- | --- |
| Change pricing | Pricing rule and focused tests |
| Expose an existing quote through MCP | New tool controller and tests, plus its declaration |
| Add a dependency to Quote | Constructor, provider declaration if new, and affected tests |
| Add a response field computed from existing results | Relevant presenter or controller and contract test |
| Switch a future storage provider | Adapter, binding, configuration and conformance tests |

## 8. Acceptance walkthrough

- Create a clean service and start both transports with one command after scaffolding. No external processes or manual startup edits.
- Add Quote and Estimate. Test both with plain Go tests. Neither imports Groot runtime, transports or storage drivers.
- Register one HTTP route and one distinct MCP tool. Verify equivalent quotes agree and the tool also returns estimates. Verify an unregistered method is inaccessible.
- Disable either transport. The other still starts and does not initialize dependencies exclusive to the disabled transport.
- Remove a required provider, introduce a cycle and duplicate a tool name in separate tests. Each should produce an actionable diagnostic before accepting traffic.
- Regenerate twice. The second run produces no diff. Confirm ordinary Go builds and tests succeed from a fresh checkout.
- Give another developer or agent a request to add a second tool. Success means no manual changes to the runtime, existing HTTP handler or business rule.

## 9. Inbound and outbound conventions

Choose the directory by who initiates the call. HTTP handlers, MCP tools and queue consumers drive the application from `adapters/inbound`. Repositories, external API clients and queue publishers implement capabilities the application calls through `adapters/outbound`. Scaffold a shared business-facing inbound interface when exposing a use case. A port describes what the application can do. A client-specific DTO, route registration or tool schema stays in its adapter. The application also owns the outbound contracts that storage and other integrations implement.

| Proposed command | Responsibility |
| --- | --- |
| `groot generate port inbound invoices/previewer` | Create the consumer-facing application contract under ports/inbound. Bind its implementation when selected. |
| `groot generate http invoices/preview` | Create the route, handler and test in `adapters/inbound/httpapi`. Select the existing Previewer for this example. |
| `groot generate mcp invoices/preview-plan` | Create a tool in `adapters/inbound/mcp` consuming Previewer and PlanSplitter. |
| `groot generate port outbound invoices/plan-store` | Create the storage contract under ports/outbound. |
| `groot generate adapter outbound invoices/memory` | Create the storage implementation and contract tests in `adapters/outbound/memory`. |

The CLI checker permits `adapters/inbound` to consume inbound ports and rejects imports of concrete services, outbound ports and outbound adapters. Use the composition root for bindings. Expose no new operation automatically merely because a port exists.

## 10. Typed configuration is required

Use typed configuration structs for injected settings. Load environment or file values at startup, apply defaults and validate before mounting the selected hosts. Example types include HTTPConfig, MCPConfig and DatabaseConfig. Inject only the relevant struct into a provider. Distinct named types prevent collisions between unrelated values with the same primitive types. Keep secrets out of generated files, logs and diagnostics.

A typed config can be an injector input. The runtime reads values and passes them to the generated function. Wire resolves types at generation time. Changing the database address needs a restart with new values, without rewiring. Changing the constructor's required config type requires regeneration. Domain code receives business values only.

---

[Design overview](documentation.md) · [Next chapter](architecture.md)
