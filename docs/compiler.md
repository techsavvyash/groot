---
title: "09 · Compiler and public IR"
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

TypeScript is a separate npm workspace. Effect is the application programming model, including typed failures, context services, layers and scoped cleanup. Pure calculations can stay synchronous. The backend should reject unmanaged execution inside services. A deployed TypeScript service needs no Go installation. The Go CLI calls the TypeScript backend for Effect services. See the [quickstart](quickstart.md).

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

The CLI orchestrates `groot build`. Go uses Wire and the native compiler. TypeScript uses generated Layer composition and strict type checking. A backend may run as a separate process using versioned JSON over standard streams. This protocol remains a design target. Diagnostics belong on stderr when stdout is reserved for machine output.

The current Go build checks existing wiring and writes `./service`. The target distribution groups executables under `dist/app`, OpenAPI and MCP manifests under `dist/contracts` and sanitized architecture, error and build metadata under `dist/groot`. Do not package deployment secrets.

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

The [IR 1.0 schema](ir-v1.md) covers the provider graph. The other models describe planned extensions. Prefer semantic identity over file paths. A source location helps a developer fix a problem and may change without changing the capability. Refuse duplicate IDs and dangling references. A public schema should have positive and negative fixtures in both languages before a stable release.

### Worked example

A Go `int64` amount and an Effect `bigint` can represent the same logical signed integer. Their HTTP contract might use a decimal string to preserve precision in JavaScript. Their Postgres column may be `BIGINT`. Compare the logical, wire and storage representations separately when reviewing a change.

A refund operation might authorize a reversal, persist the outcome and publish an event. Its workflow can reference the store contract and outgoing event. The compiler can then flag an event published before commit if the ordering is known. It cannot prove those semantics from a method name. A provider claiming atomic uniqueness still needs a concurrent contract test.

## Compatibility and uncertainty

Record evidence for claims. A known literal, a startup configuration reference, an unresolved expression and an invalid binding have different meanings. Preserve safe expressions such as string concatenation and field references. Never run arbitrary application code to resolve them. Unresolved required bindings block the build. Partial workflows or dynamic route information must carry limits on the conclusions tools can draw.

Compare two IR snapshots by ID and direction of data flow. A required request field can break existing callers. Removing a response field can break readers. Adding an enum variant requires checking consumer expectations. Report destructive storage changes, new required configuration and retry changes separately from wire compatibility.

## Part 2 · Generation plans

An optional `application.yaml` will express desired architecture. It is distinct from `groot.yaml` project settings and deployment values. Plan edits against the current IR, preview the affected files, apply safe source edits and reanalyze. Confirm the requested graph change and preserve handwritten logic. A future `groot generate ... --dry-run --json` can provide this plan to an agent. The same indexes can power targeted context, dependency graphs and impact queries.

[Continue to explicit providers →](providers.md)
