---
title: "Public errors"
---

# Define a public error

Suppose a shipment exceeds a customer's negotiated limit. Clients need a stable code and the maximum allowed value. Put both in the module's error catalogue so HTTP, MCP and telemetry can refer to the same failure.

## Add an error definition

From a shipping quickstart with no error catalogue, run these commands. Skip the first command if the module already has a catalogue.

```sh
groot generate errors shipping
groot generate error shipping/over-limit --kind conflict --detail limit:integer
groot wire
groot inspect errors --json
```

Find `shipping.over_limit`, status `409`, the `limit` detail and outcome `rejected`. Defining a failure adds it to the catalogue. You still choose which operations can expose it and when to return it.

## Select the category

| CLI kind | HTTP | Typical condition |
| --- | --- | --- |
| `invalid` | 400 | Invalid combination of otherwise valid inputs |
| `not_found` | 404 | No shipment for that ID |
| `conflict` | 409 | Order conflicts with the current account limit |
| `precondition_failed` | 412 | The client supplied an old version |
| `unavailable` | 503 | A required rate service is down |

A [request validation failure](validation.md) can happen before the service runs. An unexpected internal exception should remain private.

## Apply a parcel limit

Try this with the [second HTTP route](http.md#choose-another-path) at `/v2/shipping/price`. Generate that route first if you have only `/v1/shipping/quote`. This adds a required `weightKg` field to the second route. The original quote stays unchanged.

For this example, the carrier accepts up to 15 kg per parcel. Keep the threshold and comparison together in the domain. Use the section for your language.

### Go

Create `internal/shipping/domain/parcel.go`. Create the `domain` directory if needed.

```go
package domain

const MaxWeightKg = 15

func AcceptsParcel(weightKg int) bool {
	return weightKg <= MaxWeightKg
}
```

Open `internal/shipping/adapters/inbound/httpapi/price.go`. Add these imports to the existing import block. Use the module path in `go.mod` if your project name differs.

```go
"example.com/shipping-go/internal/shipping/domain"
"github.com/techsavvyash/groot/runtimes/go/fault"
"github.com/techsavvyash/groot/runtimes/go/httpx"
```

Add this field next to `Value` in `PriceInput.Body`.

```go
WeightKg int `json:"weightKg" minimum:"1"`
```

Add `Errors: []int{409},` inside the `huma.Operation` literal. Insert the following at the beginning of the handler, before it calls the quote port.

```go
if !domain.AcceptsParcel(input.Body.WeightKg) {
	failure := fault.WithDetails(inbound.ErrOverLimit, map[string]any{
		"limit": domain.MaxWeightKg,
	})
	return nil, httpx.Public(ctx, failure, inbound.ErrOverLimit)
}
```

Groot generated `inbound.ErrOverLimit` and the binding in `internal/shipping/errors.go`. `httpx.Public` checks the failure against the operation's allowed errors before sending it.

### Effect TypeScript

Create `src/modules/shipping/domain/parcel.ts`. Create the `domain` directory if needed.

```typescript
export const maxWeightKg = 15
export const acceptsParcel = (weightKg: number) => weightKg <= maxWeightKg
```

Open `src/modules/shipping/adapters/inbound/http/price.ts`. Keep the generated imports, `Metadata`, `Output` and `handle`. Replace the existing `Input` and `declaredErrors` exports with the following imports and declarations.

```typescript
import { acceptsParcel, maxWeightKg } from "../../../domain/parcel.js"
import { OverLimit } from "../../../errors/over-limit.js"

export const Input = Schema.Struct({
  value: Schema.String,
  weightKg: Schema.Int.check(Schema.isGreaterThanOrEqualTo(1))
})
export const declaredErrors = ["shipping.over_limit"] as const
```

Inside `handle`, add this check at the beginning of the `Effect.gen` function before the quote port runs.

```typescript
if (!acceptsParcel(input.weightKg)) {
  return yield* Effect.fail(new OverLimit({ details: { limit: maxWeightKg } }))
}
```

## Try the failure

From the project root, rebuild the wiring and start the host.

```sh
groot wire
groot check
groot run
```

In a second terminal, try booking a 20 kg parcel.

```sh
curl -isS http://127.0.0.1:8080/v2/shipping/price \
  -H 'Content-Type: application/json' \
  -d '{"value":"local","weightKg":20}'
```

Expect HTTP **409** with the following body.

```json
{"code":"shipping.over_limit","message":"Over limit","details":{"limit":15}}
```

Try `15` instead. The same route now returns the normal quote. A weight of `0` fails [input validation](validation.md) before the domain rule runs.

Only declared fields belong in the response. Leave raw driver errors, tokens and private values out of public messages. Stop the host, [export the contract](openapi.md#track-a-contract) and check the 409 response. The [full error reference](contracts.md#public-failures) covers MCP, detail types and redaction.
