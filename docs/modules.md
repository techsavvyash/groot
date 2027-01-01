---
title: "Modules and wiring"
---

# Organize a module

Keep the operations for one business capability together. The shipping module can own a quote, a rates port and two adapters. The application root decides which modules and transports to load.

## Create a module

Run this in a fresh project to create a compact module with two private operations. Skip this step if you already have a shipping module.

```sh
groot generate module shipping --layout compact
groot generate service shipping/quote
groot generate service shipping/tax
groot inspect module shipping --json
```

The module entry point is `internal/shipping/module.go` in Go and `src/modules/shipping/module.ts` in TypeScript. The bootstrap in `internal/bootstrap/` or `src/bootstrap/` connects it to the application. Adding a source file on its own does not register a provider.

## Read a provider declaration

In Go, a constructor supplies a concrete value. The `As` clause tells the compiler which port that value satisfies.

```go
groot.Provide(app.NewQuote).As(groot.Port[inbound.Quote]())
```

In TypeScript, an Effect supplies the service and `as` associates its result with the context tag.

```typescript
Groot.provide(QuoteService).as(Quote)
```

To expose a second port through the same object, [bind it to the existing service](ports.md#give-one-service-two-ports). For interchangeable implementations, use a [provider family](provider-switching.md).

## Split a growing module

```sh
groot refactor module shipping --layout split
groot wire
groot inspect module shipping --json
groot check
```

Look for `services.go` or `services.ts` next to the module entry. The public module and provider identities stay the same. Other application modules keep referring to the one exported module. Use `--layout compact` to bring declarations back together.

## Regenerate composition

Run `groot wire` whenever the provider graph, a port binding or a transport registration changes. Go emits constructor calls through Wire. The TypeScript backend composes Effect Layers. The generated output is reviewable in [both project layouts](project-layout.md#open-the-application).

A missing dependency usually means that an implementation has not been registered for the required port. Run `groot inspect providers --json` and compare the consumer's port ID with each provider's `portIds`. The [provider guide](providers.md) explains scope, shared instances and ambiguous bindings.
