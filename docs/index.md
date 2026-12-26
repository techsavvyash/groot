---
title: "00 · Design overview"
---

# Groot system design

**Groot is a microservice framework with a Go CLI.** A team writes its business rules once, chooses what HTTP and MCP clients can do, and binds storage through interfaces. Groot handles scaffolding, compile-time wiring, lifecycle and architecture checks.

> **[Scaffold a Go or TypeScript service →](quickstart.md)** · [Generate a feature and ship it](generation.md) · [Host a service](hosting.md) · [Operate PostgreSQL](migrations.md)

The Go CLI generates services with HTTP, OpenAPI and MCP over HTTP in both languages. Go uses Wire and supports MCP stdio. TypeScript uses Effect Layers. Both backends emit [IR 1.0](ir-v1.md). See the [2.0 model](ir-v2.md) for the extended application schema, [generation plans](planning.md) for previewing changes and [architecture queries](queries.md) for reviewing compatibility.

[Implementation checklist and verification](implementation.md) tracks which parts of this design have passed acceptance tests.

## Current design

Read the [public IR 1.0 specification](ir-v1.md) for the shared Go and TypeScript contract. Start with [the compiler and public IR](compiler.md), [explicit modules and provider identity](providers.md) and [typed configuration](configuration.md). These chapters supersede earlier wiring sketches. Earlier chapters record the design process and native library experiments. Proposed commands may differ from the working CLI.

## The problem

Every service starts with the same decisions about package layout, dependency injection, routes, configuration, validation, and tests. Repeating those decisions costs time and context for developers and coding agents. A predictable structure lets either add a tool or change a rule in a few known files. A failed architecture check should point directly to the offending dependency.

The first milestone is a service that starts locally without infrastructure. Adding a second client should leave the business rules and startup code untouched.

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

[Follow the Books example](books-preview.md) through the Go types, handlers, generated wiring and tests.

## Decisions and trade-offs

| Decision | Status and rationale |
| --- | --- |
| Hexagonal architecture and DDD | Agreed. The application owns inbound and outbound ports. Adapters isolate protocols and persistence. |
| Compile-time injection | Agreed. Reviewable Go calls and dependency checks are required. The Go backend uses [GoForj Wire](wire-experience.md). |
| Typed configuration | Agreed. Validate on startup and inject only the relevant settings. |
| HTTP and OpenAPI | Implemented in Go. [Huma on ServeMux](huma-experience.md) produced typed validation and documentation. Chi and Fiber also passed the tested scenarios. |
| MCP | Implemented in Go. The [official Go SDK](mcp-experience.md) handled tool discovery, JSON Schema and three transport modes. |
| Data ownership | Each service defines required consistency. The preview reads a memory store. Durable writes and external effects require additional tests. |
| Dependencies | Prefer native APIs. Evaluate maintenance and licensing before taking on a fork. |

## Reading order

1. [Developer workflow](framework.md) defines the project conventions and CLI.
2. [Architecture and reliability](architecture.md) sets the boundaries and describes transactional writes, outbox delivery and recovery.
3. [Books walkthrough](books-preview.md) applies those rules to one feature.
4. [Dependency injection](wiring.md) explains how modules become an application.
5. [Contracts and checks](contracts.md) specifies errors, telemetry, documentation and deterministic enforcement.

The evidence chapters cover [Wire](wire-experience.md), [Huma](huma-experience.md) and [MCP with three HTTP routers](mcp-experience.md). The [Shipping appendix](developer-api.md) preserves an earlier API alternative.

## Evidence and open decisions

The combined stack returned the same invoice total through HTTP and MCP. The captured [OpenAPI document](books.huma.openapi.json), [MCP tool listing](books.mcp.tools.json) and [tool response](books.mcp.result.json) provide examples for contract tests. Compare the [original OpenAPI target](books.openapi.json) to see why error-code enrichment remains open.

- **Go baseline.** Go 1.25 worked with Huma v2.39.0, Wire v1.4.0 and MCP SDK v1.9.1. The broader router tests used Go 1.26.10 and Huma v2.41.0. The checkout uses Go 1.25.0 as its baseline.
- **Public contracts.** Agree on error-code enums, field-level redaction, MCP schema constraints and compatibility checks.
- **Operations.** Verify authentication, access-aware discovery, telemetry export, long-lived connections and graceful shutdown under load.
- **Storage.** Prove equivalent semantics with a durable adapter. Test concurrency, retries, migrations and crash recovery before relying on transactional guarantees.

[Start with the developer workflow →](framework.md)
