---
title: "Ports"
---

# Declare a port

A port names a capability. An inbound port tells another component what it can ask the application to do. An outbound port tells an adapter what the application needs from it. The interface or tag lives with the module that owns the contract.

## Inbound ports

The [shipping service](services.md) gives both transports a `Quote` port. In Go, open `internal/shipping/ports/inbound/quote.go`.

```go
type Quote interface {
	Execute(context.Context, string) (string, error)
}
```

In TypeScript, open `src/modules/shipping/ports/inbound/quote.ts`. The tag identifies the capability at composition time.

```typescript
import * as Context from "effect/Context"
import type * as Effect from "effect/Effect"

export class Quote extends Context.Service<Quote, {
  execute(value: string): Effect.Effect<string, unknown>
}>()("shipping/Quote") {}
```

The HTTP route and MCP tool are inbound **adapters**. Each translates its own protocol into a call to `Quote`. Neither protocol appears in the port's signature.

## Give one service two ports

From either shipping quickstart, add a second inbound name for the same implementation.

```sh
groot generate port inbound shipping/estimate --implementation Quote
groot wire
groot inspect providers --json
```

Find the provider for `Quote` in Go or `QuoteService` in TypeScript. Its `portIds` contains both `port:shipping/inbound/Quote` and `port:shipping/inbound/Estimate`. Both references resolve to the same application-scoped provider. A new port alone publishes no endpoint.

## Outbound ports

Suppose the price list now lives in a store. Declare what the application needs before choosing a driver.

```sh
groot generate port outbound shipping/rates
```

Open `ports/outbound/rates.go` or `ports/outbound/rates.ts` inside the shipping module. The generated key-value example has two operations.

| Capability | Go | Effect TypeScript |
| --- | --- | --- |
| Save a value | `Save(ctx, key, value) error` | `save(key, value)` returns an Effect |
| Load a value | `Load(ctx, key)` returns value, found and error | `load(key)` yields a string or `undefined` |

A missing rate and a failed read are different outcomes. Keep that distinction when you design a domain-specific port. Continue with [storage adapters](adapters.md#bind-an-implementation) to supply `Rates` and request it from a service.

## Check a change

```sh
groot impact port:shipping/inbound/Quote --json
```

Review the callers before changing the input or output. Two modules can each own a `Quote` port. Use the full module-qualified ID in inspection commands to disambiguate them.
