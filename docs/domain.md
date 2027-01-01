---
title: "Domain rules and checks"
---

# Keep the domain independent

Which file should change when a local delivery goes from USD 5 to USD 6? The price belongs in the domain. A new HTTP path belongs in an inbound adapter. Reading a rate from a database is an outbound adapter's job.

Finish the [Go](quickstart-go.md) or [Effect TypeScript](quickstart-typescript.md) quickstart first. Keep the test for both destinations and stop `groot dev`. Move the price into a function that works in integer cents. Both clients should still see the same string.

## Go

Create **`internal/shipping/domain/price.go`**, including the directory if needed.

```go
package domain

func PriceCents(zone string) int {
	if zone == "local" {
		return 500
	}
	return 1200
}
```

Replace **`internal/shipping/app/quote.go`**. The import below assumes the default `shipping-go` project name. If you chose a different module path, use the first line of `go.mod` to find it.

```go
package app

import (
	"context"
	"fmt"

	"example.com/shipping-go/internal/shipping/domain"
)

type Quote struct{}

func NewQuote() *Quote { return &Quote{} }

func (*Quote) Execute(ctx context.Context, zone string) (string, error) {
	if err := ctx.Err(); err != nil {
		return "", err
	}
	cents := domain.PriceCents(zone)
	return fmt.Sprintf("USD %d.%02d", cents/100, cents%100), nil
}
```

## Effect TypeScript

Create **`src/modules/shipping/domain/price.ts`**, including the directory if needed.

```typescript
export const priceCents = (zone: string): number =>
  zone === "local" ? 500 : 1200
```

Replace **`src/modules/shipping/app/quote.ts`**. The domain function stays pure. The service still supplies an Effect for the caller to run.

```typescript
import * as Effect from "effect/Effect"
import { priceCents } from "../domain/price.js"

export const QuoteService = Effect.succeed({
  execute: (zone: string) => Effect.sync(() => {
    const cents = priceCents(zone)
    return `USD ${(cents / 100).toFixed(2)}`
  })
})
```

## Verify the refactor

Run the checks from the project root in either language.

```sh
groot check --json
groot test
```

Expect `[]` and passing tests for both destinations. The service signature, [HTTP route](http.md) and [MCP tool](mcp.md) are unchanged. There is no new provider to register.

## See the boundary check fail

Try this optional exercise in your tutorial project. Create **one** temporary file next to the domain rule, using the example for your language.

In Go, add **`internal/shipping/domain/boundary_example.go`**.

```go
package domain

import "net/http"

const Accepted = http.StatusAccepted
```

In TypeScript, add **`src/modules/shipping/domain/boundary_example.ts`**.

```typescript
import { STATUS_CODES } from "node:http"

export const accepted = STATUS_CODES[202]
```

```sh
groot check --json
```

This time the command should exit with a failure. Look for `GRT101`, the file, line, dependency chain and remediation. Groot follows local imports too, so moving the HTTP import into a shared helper still leaves the domain coupled to HTTP.

```sh
groot explain GRT101
```

Delete the temporary `boundary_example` file you just created. Run `groot check --json` again and expect `[]`. In a real service, express the outcome in business terms and let the [HTTP adapter](http.md#where-the-route-lives) choose a status.

## Where checks run

`groot run`, `groot dev` and `groot build` check the project before starting a new revision. Direct language commands bypass the Groot checks. Include `groot check` in CI for each build profile you ship. Read the [architecture guide](architecture.md) for larger consistency boundaries or [add a port](ports.md#outbound-ports) when prices come from an external source.
