---
title: "Services"
---

# Write a service

A service is an application operation you can exercise without opening a socket. The shipping quote takes a destination and returns a price. HTTP and MCP decide how to receive the destination and present the answer.

## Start with a private operation

Inside a fresh Groot project, run the following commands. If you already finished a shipping quickstart, skip generation and open the service file.

```sh
groot generate service shipping/quote --dry-run
groot generate service shipping/quote
groot inspect module shipping --json
```

The generator creates an implementation, an inbound port, a provider and a test. The operation is private until a caller exposes it. Run `groot routes` to see the current HTTP surface.

## Go

In `internal/shipping/app/quote.go` the constructor returns a concrete pointer. Its method satisfies the `Quote` interface in `ports/inbound`.

```go
func (*Quote) Execute(ctx context.Context, value string) (string, error) {
	if value == "local" {
		return "USD 5.00", ctx.Err()
	}
	return "USD 12.00", ctx.Err()
}
```

The caller supplies the context. Pass it through to any dependency so cancellation and deadlines propagate. The [Go quickstart](quickstart-go.md#test-both-destinations) includes the complete test.

## Effect TypeScript

In `src/modules/shipping/app/quote.ts` acquisition and execution are separate effects.

```typescript
import * as Effect from "effect/Effect"

export const QuoteService = Effect.succeed({
  execute: (value: string) =>
    Effect.succeed(value === "local" ? "USD 5.00" : "USD 12.00")
})
```

Keep the Effect in the return type. Run it at the host boundary or in [a test](quickstart-typescript.md#test-both-destinations). When a service needs another port, use `Effect.gen` and `yield*` the tag during acquisition.

## Add a caller

Skip these commands if you already generated both adapters in a quickstart.

```sh
groot generate http shipping/quote
groot generate mcp shipping/quote
groot wire
groot check
```

The generated adapters call the same port. A change to the calculation affects both. Changing a route leaves the MCP tool name alone.

## Give the business rule a home

The string envelope is useful for the first exercise. For richer inputs, give the calculation a domain type with business names. In Books, the preview service delegates to a price function using integer paise. The HTTP handler turns JSON into those arguments. The MCP handler also asks for a payment plan.

Try [moving the quote into a domain function](domain.md) and run the boundary check yourself. Read the [Books pricing rule](books-preview.md#2-find-the-business-rule) and the [inbound and outbound ports](ports.md) it uses. Keep database drivers, HTTP and MCP packages, framework registration and telemetry exporters outside the application and domain code. `groot check` reports forbidden dependencies before startup.
