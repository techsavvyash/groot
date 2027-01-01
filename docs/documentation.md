---
title: "Introduction"
---

# Groot documentation

Build a microservice in Go or Effect TypeScript. Put the business rule in a service, expose it through HTTP and MCP, and choose a storage adapter when you need one.

- [**Go quickstart** Build a shipping quote with Go interfaces and Wire.](quickstart-go.md)
- [**TypeScript quickstart** Build the same quote with Effect services and Layers.](quickstart-typescript.md)

[Install Groot and try Books](quickstart.md) to see a working invoice API before writing code. Already have a project? [Find a CLI command](cli.md) or [diagnose an error](troubleshooting.md).

## How a service fits together

An HTTP client posts a destination. An assistant calls an MCP tool with the same input. Each adapter translates its request and calls the same inbound port. The service decides the price. If the price depends on stored rates, it calls an outbound port.

That separation is the starting point of [hexagonal architecture](architecture.md). [Explore the project files](project-layout.md), then [move a price rule into the domain](domain.md) and see Groot catch a forbidden dependency.

## Define your application

- [**Services** Write and test a business rule.](services.md)
- [**Ports** Define what callers and dependencies can do.](ports.md)
- [**Modules** Group declarations and split a growing feature.](modules.md)
- [**Dependency injection** Share one provider across multiple ports.](providers.md)
- [**Typed configuration** Set defaults, validate and reload values.](configuration.md)
- [**Plan from YAML** Review the changes before generating code.](planning.md)

## Expose an operation

- [**HTTP routes** Choose methods, paths and handlers.](http.md)
- [**MCP tools** List tools and make a real call.](mcp.md)
- [**Controllers** Combine services in an adapter.](controllers.md)
- [**Validation** Find the field that failed.](validation.md)
- [**Public errors** Return a stable code with typed details.](errors.md)
- [**OpenAPI** Inspect, export and check your contracts.](openapi.md)

## Connect storage

- [**Storage adapters** Add a repository behind an outbound port.](adapters.md)
- [**Provider selection** Choose an implementation at startup or build time.](provider-switching.md)
- [**PostgreSQL** Review and apply migrations.](migrations.md)
- [**Transactions** Commit related writes together.](transactions.md)
- [**Outbox** Queue work for a later delivery.](outbox.md)
- [**Books tutorial** Follow a real catalog from memory to PostgreSQL.](books-preview.md)

## Run and ship

- [**Local development** Reload a healthy revision and select transports.](development.md)
- [**Middleware and CORS** Handle browser preflights.](middleware.md)
- [**Authentication** Protect HTTP and MCP with Heimdall.](heimdall.md)
- [**Tests** Check business rules and provider choices.](testing.md)
- [**Observability** Inspect a live operation and trace failures.](telemetry.md)
- [**Deployment** Build a portable service and check readiness.](build.md)

## Which version should I use?

Use **Groot v0.5.0 or later** for these guides. [Install with curl or Go](quickstart.md#install-groot), or run `groot upgrade` if you already have Groot. Both install methods include [project migration and cleanup](quickstart.md#project-files-and-cleanup) and [build-time provider selection](provider-switching.md#choose-at-build-time).

## Go deeper

Review [the complete transport contracts](contracts.md), compare [two API revisions](queries.md) or inspect [the compiler model](ir-v2.md). The [design overview](design.md) explains the decisions behind Groot. Earlier studies and proposals live in the **Design & research** folder.
