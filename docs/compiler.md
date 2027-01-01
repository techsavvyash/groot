---
title: "10 · Compiler design"
---

# What the compiler knows

**Decision.** Groot's CLI and shared compiler are written in Go. Each backend analyzes its own language. Native source is authoritative. The public intermediate representation (IR) records what the compiler found. Its version evolves independently of the CLI and runtimes.

## Repository boundaries

| Location | Owns |
| --- | --- |
| `cmd/groot` and `internal/cli` | Commands, output and exit status |
| `backends/go` | Go analysis, generators, Wire inputs and native compilation |
| `runtimes/go` | Independently consumable Go module with HTTP, MCP, lifecycle and error handling |
| `backends/typescript` | Effect and TypeScript Compiler API analysis |
| `runtimes/typescript` | Effect-native application dependencies |
| `spec/ir` | Public schema and conformance examples |

TypeScript is a separate npm workspace. Effect is the application programming model, including typed failures, context services, layers and scoped cleanup. Pure calculations can stay synchronous. The backend checks for unmanaged execution inside services. A deployed TypeScript service needs no Go installation. The Go CLI calls the TypeScript backend for Effect services. See the [quickstart](quickstart.md).

## Compilation

```mermaid
flowchart LR
  S["Native declarations"] --> A["Backend analysis"]
  A --> I["Resolve IR"]
  I --> V["Validate architecture"]
  V --> W["Generate composition"]
  W --> T["Wire or Effect checks"]
  T --> B["Native build"]
```

The CLI orchestrates `groot build`. Go uses Wire and the native compiler. TypeScript uses generated Layer composition and strict type checking. The Go CLI communicates with the TypeScript analysis backend using [versioned JSON over standard streams](https://github.com/techsavvyash/groot/tree/main/internal/backendprotocol). It checks the backend, protocol and runtime interface before using its results. Diagnostics belong on stderr when stdout is reserved for machine output.

The build checks native wiring before packaging. The [portable distribution](quickstart.md) groups executables under `dist/app`, OpenAPI and MCP manifests under `dist/contracts` and sanitized architecture, error and build metadata under `dist/groot`. Do not package deployment secrets.

### What happens on a development edit

`groot dev` prepares a private copy, regenerates wiring there and checks the result before starting a replacement. It keeps the old service available while that happens. A rejected edit leaves the last healthy service running. The [Books exercise](books-preview.md#5-change-the-application) measures how long it takes for a valid edit to reach both transports.

Go reuses a successful package load within one read-only pass when the project root and ordered package patterns match. A new pass loads fresh source. Contract export captures its own source bytes for the compiler overlay.

For projects with tracked APIs, the TypeScript backend can advertise `review-contracts` in protocol v1. One request checks native wiring and shares a compiler program across architecture analysis, model inspection and contract projection. The CLI still compares the results with the tracked files and runs the project's typecheck. Older backends use the separate operations. A failed review blocks the revision. Groot compares source, wiring and tracked contract bytes before and after the project's typecheck. It also checks the npm build script before `groot run` starts a service. If a hook changes those inputs, the command fails with the affected path. Run code generation before these checks. Build outputs in `dist` and incremental TypeScript state may change.

A development reload runs the checks in a private copy. It reads the model of a successful candidate again for the live operation list and selected transports. Direct commands run project scripts in your working directory. They report a changed input and stop, leaving any edits on disk for you to review.

## What belongs in the IR

Use typed entities with explicit references. Derive reverse edges for impact queries. A module owns providers. Each provider exposes one or more ports. A handler can require several ports without exposing the entire service. A requirement identifies a capability, while a binding selects the provider that satisfies it.

| Model | Data and reason to capture it |
| --- | --- |
| Architecture | Application, modules, domain values, services, adapters, ports, handlers and source locations for import and ownership checks |
| Types | Scalars, records, collections, references, aliases, unions, generics, opaque types and constraints. Track nullability separately from optional fields. |
| Contracts | Operations, input and output schemas, public errors, HTTP routes, MCP tools and events. Preserve each transport's wire shape. |
| Dependencies | Constructors, requirements, bindings, provider scopes and resource lifetimes for composition |
| Configuration | Typed keys, constraints, sensitivity, lifecycle and symbolic references. See [configuration](configuration.md). |
| Workflows | Declared steps, branches, joins, retries, timeouts, compensations and transaction boundaries. Mark inferred flows as incomplete. |
| Storage | Logical identity, uniqueness, consistency and atomicity alongside provider-specific indexes, migrations and physical schemas |
| Topology | Cross-service operations, events, queues, deadlines and retry policies. Combine application documents at workspace level. |
| Observability | Stable operation IDs, error codes, span names and bounded attributes. Actual traces stay in the telemetry backend. |
| Runtime | Selected resources, middleware, transport hosts, lifecycle and health checks |

The [IR 1.0 schema](ir-v1.md) covers the provider graph. The [2.0 application schema](ir-v2.md) covers all sections and records where analysis is incomplete. Prefer semantic identity over file paths. A source location helps a developer fix a problem and may change without changing the capability. Refuse duplicate IDs and dangling references. A public schema should have positive and negative fixtures in both languages before a stable release.

### Worked example

A Go `int64` amount and an Effect `bigint` can represent the same logical signed integer. Their HTTP contract might use a decimal string to preserve precision in JavaScript. Their Postgres column may be `BIGINT`. Compare the logical, wire and storage representations separately when reviewing a change.

A refund operation might authorize a reversal, persist the outcome and publish an event. Its workflow can reference the store contract and outgoing event. The compiler can flag an event published before commit when the ordering is known. [Workflow guards](ir-v2.md) let a reviewer follow conditions back to typed inputs and configuration keys. It cannot prove those semantics from a method name. A provider claiming atomic uniqueness still needs a concurrent contract test.

## Compatibility and uncertainty

Record evidence for claims. A known literal, a startup configuration reference, an unresolved expression and an invalid binding have different meanings. Preserve safe expressions such as string concatenation and field references. Never run arbitrary application code to resolve them. Unresolved required bindings block the build. Partial workflows or dynamic route information must carry limits on the conclusions tools can draw.

Compare two IR snapshots by ID and direction of data flow. A required request field can break existing callers. Removing a response field can break readers. Adding an enum variant requires checking consumer expectations. Report destructive storage changes, new required configuration and retry changes separately from wire compatibility.

## Part 2 · Generation plans

Use [generation plans](planning.md) to create a new service or apply changes to an existing project. The [project schema](https://groot.techsavvyash.dev/spec/project/v2/project.schema.json) defines `groot.yaml`. Its optional `plan` reuses the [application intent schema](https://groot.techsavvyash.dev/spec/application/v1/application.schema.json) for modules, ports, services, adapters, families and transport registrations. `groot generate ... --dry-run --json` gives a machine-readable plan for a single change. Groot stages the edit and checks the graph again before publishing it.

[Continue to the provider IR →](ir-v1.md)
