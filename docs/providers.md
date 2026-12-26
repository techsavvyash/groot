---
title: "10 · Modules and providers"
---

# One provider, multiple ports

**Decision.** Register architecture explicitly through one module entry point. Keep declarations together in a small module or extract ordinary values into sibling files. Both forms should produce equivalent architecture after removing source coordinates. Constructor signatures supply the dependencies.

## A payment service in two languages

The target application root imports modules and enables transports. Each module has one `module.go` or `module.ts` entry point. Split files can hold services, adapters, handlers, configuration and errors. Reserve standalone ports and bindings for cases needing separate selection. The following snippets show the declaration design.

```go
// module.go
var Module = groot.Module{Name: "payments", Services: Services}

// services.go
var Services = groot.Services(
    groot.Provide(app.NewPaymentService).As(
        groot.Port[inbound.PaymentCreator](),
        groot.Port[inbound.PaymentRefunder](),
    ),
)
```

```typescript
// module.ts
export const PaymentsModule = Groot.module({
  name: "payments", services: Services
})

// services.ts
export const Services = Groot.services(
  Groot.provide(PaymentService).as(PaymentCreator, PaymentRefunder)
)
```

HTTP can depend on PaymentCreator alone. MCP can use both capabilities. Each transport owns its request types and registrations. Controller methods and standalone registrations can coexist. Keep native Huma and Effect API declarations near handlers so their schemas drive OpenAPI. A capability is exposed only through an explicit transport registration.

## Construction invariants

1. Declare a provider once. Every exposed port must be compatible with its implementation.
2. The default scope is one instance per application graph. Separate application graphs have separate instances.
3. Every binding to a provider in that scope shares the object. Each acquisition owns one cleanup.
4. Missing or ambiguous bindings fail before startup. Report the declaration and source location.
5. Never run constructors during static inspection. A declaration describes how to acquire a resource.

Wire receives a single constructor and two binds in one injector.

```go
wire.NewSet(
    app.NewPaymentService,
    wire.Bind(new(inbound.PaymentCreator), new(*app.PaymentService)),
    wire.Bind(new(inbound.PaymentRefunder), new(*app.PaymentService)),
)
```

Effect builds one context containing both tags.

```typescript
const live = Layer.effectContext(Effect.gen(function* () {
  const service = yield* PaymentService
  return Context.make(PaymentCreator, service).pipe(
    Context.add(PaymentRefunder, service)
  )
}))
```

Reuse the composed layer across hosts. Two independent construction effects can build two objects. Isolated Wire and Effect probes verified identity within one graph and isolation across graphs. Request, session and transient scopes need explicit lifetime rules and remain proposals.

## Interchangeable providers

**Proposed API.** A family expresses one selection across several ports. The same repository must satisfy both contracts so a payment and its refund cannot accidentally go to different stores.

```go
groot.Family("repository").
    As(groot.Port[outbound.PaymentStore](), groot.Port[outbound.RefundStore]()).
    Providers(
        groot.Provide(memory.NewRepository).Named("memory"),
        groot.Provide(postgres.NewRepository).Named("postgres").Config(postgres.Config),
    ).Select(StorageProvider)
```

```typescript
Groot.family("repository")
  .as(PaymentStore, RefundStore)
  .providers(
    Groot.provide(MemoryRepository).named("memory"),
    Groot.provide(PostgresRepository).named("postgres").config(PostgresConfig)
  )
  .select(StorageProvider)
```

Validate every candidate structurally. Reject duplicate names, missing port implementations, an unsupported default or a cyclic selector. At startup acquire only the selected branch. Generate separate Wire construction functions behind one selector, hoisting shared resources to their common parent. In Effect, select a lazy layer and publish all tags from one acquired object. Never eagerly open unused pools.

Named injection, collections, request-time routing and live switching remain outside the current scope. [Configuration and selection →](configuration.md)
