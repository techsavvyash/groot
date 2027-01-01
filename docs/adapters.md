---
title: "Storage adapters"
---

# Connect a store through a port

Build a rate lookup with a memory store. The application calls a `Rates` port. Only the composition layer chooses the implementation. You can [add PostgreSQL](provider-switching.md) later without editing the lookup.

Use the project from either shipping quickstart. **Only in an empty project**, first run `groot generate module shipping --layout compact`. This gives both backends an explicit module for the new port.

## Define the capability

If you already created `Rates` in the [ports guide](ports.md#outbound-ports), skip this command.

```sh
groot generate port outbound shipping/rates
```

The default port has `save` and `load` operations for string keys and values. Use destination names such as `local` as keys for this exercise.

## Bind an implementation

```sh
groot generate adapter outbound shipping/memory \
  --family catalog --implements Rates --default
groot generate service shipping/lookup --requires Rates
groot generate http shipping/lookup
groot wire
groot config sync
groot inspect providers --json
```

The `catalog` family gives the port a named set of implementations. The default is `memory`. For a single permanent binding you can use `--implements Rates --bind` instead of the family flags when first generating the adapter.

The generator supplies the dependency. The service still echoes its input until you call the port. Choose the section for your language. The examples below use the generated imports and constructor signatures.

## Go lookup

In `internal/shipping/app/lookup.go`, keep the package and imports. Replace the generated type and its functions with the following.

```go
type Lookup struct {
	rates outbound.Rates
}

func NewLookup(rates outbound.Rates) *Lookup {
	return &Lookup{rates: rates}
}

func (s *Lookup) Execute(ctx context.Context, zone string) (string, error) {
	price, found, err := s.rates.Load(ctx, zone)
	if err != nil {
		return "", err
	}
	if !found {
		return "unavailable", nil
	}
	return price, nil
}
```

The generated test used an empty placeholder. In `internal/shipping/app/lookup_test.go`, keep the package and imports. Replace the test with a fake that implements the method you exercise.

```go
type rateTable struct {
	outbound.Rates
}

func (rateTable) Load(_ context.Context, key string) (string, bool, error) {
	prices := map[string]string{"local": "USD 5.00"}
	value, ok := prices[key]
	return value, ok, nil
}

func TestLookup(t *testing.T) {
	got, err := NewLookup(rateTable{}).Execute(context.Background(), "local")
	if err != nil || got != "USD 5.00" {
		t.Fatalf("got %q, %v", got, err)
	}
}
```

## Effect TypeScript lookup

Replace `src/modules/shipping/app/lookup.ts`. Acquire the port once and return a description of each read.

```typescript
import * as Effect from "effect/Effect"
import { Rates } from "../ports/outbound/rates.js"

export const LookupService = Effect.gen(function* () {
  const rates = yield* Rates
  return {
    execute: (zone: string) =>
      Effect.map(rates.load(zone), price => price ?? "unavailable")
  }
})
```

In `test/shipping-lookup.test.mjs` keep the generated imports and replace the test. Supply the port at the test boundary.

```javascript
test("looks up a rate by zone", async () => {
  const rates = {
    load: key => Effect.succeed(key === "local" ? "USD 5.00" : undefined),
    save: () => Effect.void
  }
  const read = Effect.flatMap(LookupService, service => service.execute("local"))
  const price = await Effect.runPromise(Effect.provideService(read, Rates, rates))
  assert.equal(price, "USD 5.00")
})
```

## Verify the binding

```sh
groot wire
groot test --provider shipping/catalog=memory
groot dev
```

Run the following in another terminal.

```sh
curl -fsS http://127.0.0.1:8080/v1/shipping/lookup \
  -H 'Content-Type: application/json' \
  -d '{"value":"local"}'
```

The unit test sees `USD 5.00` from the fake. The running process uses a fresh, empty memory adapter and returns `{"result":"unavailable"}`. This difference verifies that the test data stays out of the running application. A failed read still propagates an error.

Stop the server before [adding a second provider](provider-switching.md). For a real rate catalogue, design the allowed read and write operations in domain terms and test each adapter against those expectations.
