---
title: "F · Early wiring proposal"
---

# How Groot wires a Go application

> For current decisions on declarations and shared instances, see [Modules and providers](providers.md). This chapter preserves the earlier design and examples.

Design proposal · [Books example](books-preview.md)

Given a list of modules and ordinary constructors, generate the Go a developer would otherwise write in main. A successful build has no dependency container to query. The only runtime choices are settings such as enabled transports, plus failures that require real resources to detect.

## Decision and scope

**Required** — Groot generates constructor wiring before compilation. Developers declare providers and their dependencies. They never maintain the ordered calls by hand. CI checks regenerated output against committed Go files. Runtime-only DI such as Uber Fx cannot satisfy this contract.

**Recommended backend after the [native Wire experiment](wire-experience.md)** — use [GoForj Wire](https://github.com/goforj/wire) for dependency resolution. [Google Wire](https://github.com/google/wire) is archived. The choice of implementation remains open. Use the native provider set, binding, injector and cleanup conventions. Groot owns scaffolding, transport registration and application startup. Avoid duplicating graph resolution, sorting or dependency diagnostics.

**Dependency policy** — prefer supported extension points. If the backend cannot meet a required behavior, isolate a reproducer and compare a small upstream change, a maintained fork and a replacement. A fork is a supported option. No fork is needed merely to rename an API.

Before adoption, reproduce a release from pinned source and dependencies, run its upstream tests and the Books acceptance cases, and confirm a team member can carry a patch. Record the upstream URL and commit, license and notices, maintenance owner, patch list and upgrade process. For a fork, run both suites on every upstream sync, track security fixes and document how to retire each patch. Keep backend-specific imports in the assembly layer.

[GoForj Wire v1.4.0](https://github.com/goforj/wire/blob/v1.4.0/go.mod) declares Go 1.25.0 and ships under [Apache 2.0](https://github.com/goforj/wire/blob/v1.4.0/LICENSE). The original target was Go 1.24. The proposed full stack needs Go 1.25 or later. Test the generator and service module separately. A build-tagged import can still affect module dependency resolution. No minimum version change or fork has been approved.

See the [reproduction and instance count tests](wire-experience.md#follow-up-verification-of-explicit-dependencies-and-sharing). Typed configuration structs are required for injected settings.

## 1. One explicit entry point for generation

The scaffold creates **internal/bootstrap/app.go**. A module generator appends an entry here once. Hand edits are supported.

```go
package bootstrap

import (
    "example.com/books/internal/invoices"
    "github.com/techsavvyash/groot"
)

var App = groot.Application{
    Modules: groot.Modules(invoices.Module),
    Transports: groot.Transports(groot.HTTP, groot.MCP),
}
```

This file answers "what belongs in this binary?" The feature declares its dependencies in a native Wire set in **internal/invoices/providers.go**.

```go
//go:build wireinject

package invoices

import (
	"example.com/books/internal/invoices/adapters/outbound/memory"
	"example.com/books/internal/invoices/app"
	"example.com/books/internal/invoices/ports/inbound"
	"example.com/books/internal/invoices/ports/outbound"
	"github.com/goforj/wire"
)

var Providers = wire.NewSet(
	memory.NewPlans,
	wire.Bind(new(outbound.PlanStore), new(*memory.Plans)),
	app.NewPreview,
	wire.Bind(new(inbound.Previewer), new(*app.Preview)),
	app.NewPlans,
	wire.Bind(new(inbound.PlanLister), new(*app.Plans)),
	wire.Bind(new(inbound.PlanSplitter), new(*app.Plans)),
)
```

**internal/invoices/module.go** lists the transport entry points and catalog.

```go
var Module = groot.Module{
    Name: "invoices",
    Errors: Catalog,
    Handlers: groot.Handlers(
        httpapi.NewHandler,
        httpapi.RegisterPlans,
        mcptools.NewHandler,
    ),
}
```

These are declarations for the generator. They never call a provider. The Go helpers can accept heterogeneous function references. Groot checks each actual signature at generation time. For each selected module package, the CLI references its exported Providers set directly under the wireinject build tag. An empty module needs no provider set or injector until it has dependencies. An unrelated NewFoo, a test fake or a second database implementation on disk cannot accidentally join the application.

The bootstrap package must not import cmd/service. This keeps the declaration graph loadable even when wire_gen.go is missing or contains obsolete calls.

## 2. What the generator learns

Read function types from one type-checked package graph. Names below are abbreviated for people. Resolution uses Go type identity and the requesting module's visibility rules.

| Declaration | Requires | Supplies or registers |
| --- | --- | --- |
| memory.NewPlans | Nothing | *memory.Plans explicitly bound to outbound.PlanStore |
| app.NewPreview | Nothing | *app.Preview |
| app.NewPlans | outbound.PlanStore | *app.Plans |
| httpapi.NewHandler | inbound.Previewer | Register(huma.API) |
| httpapi.RegisterPlans | huma.API, inbound.PlanLister | Direct HTTP registration |
| mcptools.NewHandler | inbound.Previewer, inbound.PlanSplitter | Register(*mcp.Server) |

Two packages use the name NewPlans. No conflict occurs. The return types differ. The memory constructor supplies the outbound port. The application services supply the inbound ports. The host parameters come from the runtime. Request context, actor, path parameters and bodies are never startup dependencies.

```mermaid
flowchart LR
  Store["memory.NewPlans()"] -->|outbound.PlanStore| Plans["app.NewPlans(store)"]
  Preview["app.NewPreview()"] --> HTTP["httpapi.NewHandler(preview)"]
  Plans --> GET["httpapi.RegisterPlans(router, plans)"]
  Plans --> MCP["mcptools.NewHandler(preview, plans)"]
  Preview --> MCP
```

Arrows point from provider to consumer. Solve backwards from each handler, then emit forwards. Record the transport set that reaches each provider. Both hosts reach both application services in Books because HTTP also registers the independent plans endpoint.

## 3. Native Wire input

The CLI can scaffold the following build-tagged injector for the combined Books profile. The CLI writes the profile result and injector template. Refer to invoices.Providers directly. Wire rejected invoices.Module.Providers in the experiment.

```go
//go:build wireinject

package main

import (
    "example.com/books/internal/invoices"
    "example.com/books/internal/invoices/adapters/inbound/httpapi"
    mcptools "example.com/books/internal/invoices/adapters/inbound/mcp"
    "github.com/goforj/wire"
)

func injectCombined() (*combined, func(), error) {
    wire.Build(
        invoices.Providers,
        httpapi.NewHandler,
        mcptools.NewHandler,
        wire.Struct(new(combined), "*"),
    )
    return nil, nil, nil
}
```

## 4. Host registration

Groot emits the result type and startup glue in an ordinary Go file visible both during generation and compilation. Wire emits the body of injectCombined in wire_gen.go. RegisterPlans returns no value, so it stays outside the provider list. The following excerpt shows only the combined profile.

```go
type combined struct {
    HTTP  *httpapi.Handler
    MCP   *mcptools.Handler
    Plans inbound.PlanLister
}

func mountCombined(rt *groot.Runtime) error {
    deps, cleanup, err := injectCombined()
    if err != nil { return err }
    rt.OnClose(cleanup)
    deps.HTTP.Register(rt.HTTP)
    httpapi.RegisterPlans(rt.HTTP, deps.Plans)
    deps.MCP.Register(rt.MCP)
    return nil
}
```

Groot's generated buildApp registers catalogs, selects exactly one compiled profile and mounts its handlers before listeners start. For the first release, test three explicit roots for HTTP, MCP and combined operation. Never invoke both single-host injectors to start combined mode, which would duplicate shared instances. Test for unused provider errors in each profile. Generate roots only for supported profiles instead of enumerating all subsets of future hosts. A profile that requires implementing a second resolver is a reason to reconsider the backend.

## 5. Provider lifecycle and generation checks

Follow [Wire's cleanup contract](https://github.com/goforj/wire/blob/main/wire.go). Plain constructors return T or (T, error). A resource provider can return (T, func(), error). The provider owns cleanup on its own failure. Wire runs cleanup for previously acquired dependencies if a later constructor fails. On successful injection, Groot retains the returned cleanup and calls it once after draining requests or on subsequent startup failure. Record close errors inside the adapter's cleanup callback. Never defer cleanup inside a function that returns before serving begins.

Load the declaration package independently of stale output. Generate into a staging area with a pinned toolchain. Validate the resulting service and check for collisions with user-owned files before replacing generated artifacts. Keep original Wire diagnostics available alongside Groot's file and module context. Test stale output recovery, duplicate bindings, missing providers, failed startup, disabled hosts and deterministic regeneration before selecting the backend.

## 6. Module boundaries and diagnostics

Register each module once in App. Module imports name the modules a feature consumes. Only explicitly exported types can cross those boundaries. Reuse the defining module's instance across all importers. Reject module import cycles independently of provider cycles. V1 uses application-scoped instances. Do not automatically allocate request scopes or inject a service locator.

Example diagnostics, with illustrative line numbers.

```text
GRT201 internal/invoices/app/plans.go:18
Missing binding for outbound.PlanStore in invoices
  httpapi.RegisterPlans → app.NewPlans → outbound.PlanStore
  mcptools.NewHandler → app.NewPlans → outbound.PlanStore
Add a provider and wire.Bind for outbound.PlanStore in invoices/providers.go.

GRT202 internal/invoices/providers.go:15
Ambiguous outbound.PlanStore binding
  memory.NewPlans at providers.go:14
  postgres.NewPlans at providers.go:15
Select one implementation.

GRT203 dependency cycle
  app.NewPlans → app.NewPreview → app.NewPlans
```

Expose structured source locations and dependency paths when available. Preserve raw backend output when a diagnostic cannot be mapped. Provide a focused suggestion without making an arbitrary binding on the developer's behalf.

## 7. Edit and rebuild

| Action | Result |
| --- | --- |
| Add a parameter to a constructor whose type already has a provider | Regenerate the call with the new argument. No module edit. |
| Add an unresolved parameter | Fail with a dependency path. Keep the last valid generated file and refuse to launch the new revision. |
| Change only a calculation | Generated bytes stay identical. Do not touch the file. |
| Run groot wire | Compute, validate and update the wiring only. |
| Run groot check | Recompute in memory, compare committed bytes and fail on drift. No writes. |
| Run groot dev | Refresh wiring and documentation, validate the complete candidate, then start or reload. |
| Run groot build or groot run | Require fresh committed outputs and full checks before building or launching. |

Commit generated Go so a clean checkout supports ordinary Go builds. A direct go build can compile stale but type-correct registration calls, so CI must compare generated output. Verify reproducibility with two generations, a clean checkout, a stale constructor call, duplicate bindings, aliases, a shared dependency, disabled hosts, a failed pool constructor and reverse-order shutdown.

---

[Design overview](documentation.md) · [Previous chapter](books-preview.md) · [Next chapter](contracts.md)
