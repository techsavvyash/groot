---
title: "00 · Design overview"
---

# Groot system design

**Groot is a microservice framework with a Go CLI.** A team writes its business rules once, chooses what HTTP and MCP clients can do, and binds storage through interfaces. Groot handles scaffolding, compile-time wiring, lifecycle and architecture checks.

> **[Scaffold a Go or TypeScript service →](quickstart.md)** · [Generate a feature and ship it](generation.md) · [Host a service](hosting.md) · [Operate PostgreSQL](migrations.md)

You can [create an entire project from a reviewed YAML file](planning.md) or generate individual features. Both languages support HTTP with OpenAPI and MCP over HTTP or stdio. The Go backend uses Wire. The TypeScript backend generates native Effect Layers.

## Find a design decision

- [Modules and providers](providers.md) explains how one instance can supply multiple ports and how a startup setting selects its implementation.
- [Typed configuration](configuration.md) covers immutable snapshots, secrets and deployment overrides.
- [Heimdall access](heimdall.md) protects HTTP and MCP with verified sessions, workspace permissions and checks on composed operations.
- [The compiler](compiler.md) emits [IR 1.0](ir-v1.md) for provider exports and [IR 2.0](ir-v2.md) for the full application. Use [architecture queries](queries.md) for impact and compatibility.
- [Verification and acceptance](implementation.md) links the implementation to reproducible integration tests.

The quickstart and the guides above describe the current CLI. Earlier design sketches and library experiments remain available for context.

## The problem

Every service starts with the same decisions about package layout, dependency injection, routes, configuration, validation, and tests. Repeating those decisions costs time and context for developers and coding agents. A predictable structure lets either add a tool or change a rule in a few known files. A failed architecture check should point directly to the offending dependency.

A generated service starts locally without infrastructure. Adding a second client should leave the business rules and startup code untouched.

## One request through the system

A seller asks what 12 notebooks at ₹100 each would cost in three payments. The HTTP endpoint returns the discounted total of ₹1,140. The MCP tool adds a breakdown of three ₹380 instalments. Both use the same preview service. The plans service asks a storage port which instalments are available.

```mermaid
flowchart TD
  H["HTTP preview"] --> P["Previewer"]
  M["MCP payment plan"] --> P
  M --> S["PlanSplitter"]
  P --> D["Invoice pricing rules"]
  S --> R["PlanStore"]
  R --> A["Memory adapter"]
```

[Run Books Preview in Go and Effect](books-preview.md) to compare both servers, change one pricing rule and switch the payment catalog to PostgreSQL.

## Decisions and trade-offs

| Decision | Status and rationale |
| --- | --- |
| Hexagonal architecture and DDD | Agreed. The application owns inbound and outbound ports. Adapters isolate protocols and persistence. |
| Compile-time injection | Agreed. Reviewable Go calls and dependency checks are required. The Go backend uses [GoForj Wire](wire-experience.md). |
| Typed configuration | Agreed. Validate on startup and inject only the relevant settings. |
| HTTP and OpenAPI | [Huma on ServeMux](huma-experience.md) and the Effect HTTP API use native input and output types. Each projects a separate OpenAPI contract. |
| MCP | The [official Go SDK](mcp-experience.md) and the Effect host support typed tool discovery, access checks and structured results. |
| Data ownership | Application-owned transactions and outbox delivery have [memory and PostgreSQL tests](migrations.md). Each service defines its own consistency boundary. |
| Dependencies | Prefer native APIs. Evaluate maintenance and licensing before taking on a fork. |

## Reading order

1. [Scaffold a service](quickstart.md), [add a feature](generation.md) or [review a YAML generation plan](planning.md).
2. Follow the [architecture](architecture.md) into [modules and providers](providers.md) and [typed settings](configuration.md).
3. Review [contracts and telemetry](contracts.md), configure [host access](hosting.md) and [plan database migrations](migrations.md).
4. Read the [compiler design](compiler.md) and the public formats for [provider exports](ir-v1.md) and [application structure](ir-v2.md).
5. Use [impact and compatibility checks](queries.md) before a change. The [verification guide](implementation.md) lists the corresponding tests.

Appendices A–C record the [Wire](wire-experience.md), [Huma](huma-experience.md) and [MCP](mcp-experience.md) investigations. Appendix D is the [live Books walkthrough](books-preview.md). Appendices E–G preserve the [workflow proposal](framework.md), [wiring proposal](wiring.md) and [Shipping alternative](developer-api.md).

## What has been exercised

The [Books release tests](https://github.com/techsavvyash/groot/tree/main/tests/books) scaffold both languages, compare live contracts, change a rule during development and exercise PostgreSQL with a read-only application role. See the exported [Go contracts](https://github.com/techsavvyash/groot/tree/main/examples/books/go/api) and [Effect contracts](https://github.com/techsavvyash/groot/tree/main/examples/books/typescript/api).

The [first Go OpenAPI document](books.huma.openapi.json), [tool listing](books.mcp.tools.json) and [tool result](books.mcp.result.json) remain available as historical references.

Both backends have acceptance tests for the same business rule reached over two transports, launch profiles, typed contracts, telemetry, staged generation and stand-alone packaging. The [database guide](migrations.md) covers provider selection, a rollback window and recovery. The [verification guide](implementation.md) explains how to reproduce these checks.

[Scaffold your first service →](quickstart.md)
