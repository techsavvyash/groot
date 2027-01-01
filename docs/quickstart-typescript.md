---
title: "TypeScript quickstart"
---

# Build an Effect TypeScript service

Build a shipping quote, call it over HTTP and share the same operation with an MCP client. You will write the price rule as an Effect and run it in a focused test.

You need Node.js 22.19+, npm and curl. The [Go quickstart](quickstart-go.md) builds the same service. The standalone CLI can build this TypeScript project without a Go toolchain.

## Install the CLI

If `groot version` already works, [create the project](#create-the-project). Otherwise install the latest release on macOS or Linux.

```sh
curl -fsSL https://groot.techsavvyash.dev/install.sh | sh
groot version
```

If your shell cannot find `groot`, run the PATH command printed by the [installer](quickstart.md#using-curl).

## Create the project

Start in a directory outside the Groot repository. The first TypeScript command prepares the backend with npm, so allow time for the initial download.

```sh
groot new shipping-ts --lang typescript
cd shipping-ts
```

Open `package.json`. The app already has Effect and a project-local Groot runtime. Groot has installed the dependencies. Use `npm ci` when you clone the project on another machine.

## Add a quote

```sh
groot generate service shipping/quote
groot generate http shipping/quote
groot generate mcp shipping/quote
groot wire
groot routes
```

The first command creates an Effect service, a `Context.Service` tag and a test. The next two register the service with HTTP and MCP. Wiring builds the application from your module declarations. Check the route list for this line.

```text
POST "/v1/shipping/quote" route:shipping/quote
```

## Make the first request

Start the development server and keep this terminal open.

```sh
groot dev
```

When the server is ready, run this in **a second terminal**.

```sh
curl -fsS http://127.0.0.1:8080/v1/shipping/quote \
  -H 'Content-Type: application/json' \
  -d '{"value":"local"}'
```

```json
{"result":"local"}
```

This response comes from the generated echo in `QuoteService`.

## Set a price

Charge USD 5 for local deliveries and USD 12 for every other destination. Replace **`src/modules/shipping/app/quote.ts`** with this file.

```typescript
import * as Effect from "effect/Effect"

export const QuoteService = Effect.succeed({
  execute: (value: string) =>
    Effect.succeed(value === "local" ? "USD 5.00" : "USD 12.00")
})
```

The outer Effect supplies the service. Each call to `execute` returns an Effect describing the result. The host runs it for each request.

Save the file, wait for `groot dev` to serve the new revision and repeat the request.

```json
{"result":"USD 5.00"}
```

Change `local` to `regional` to see `USD 12.00`. The [MCP tool](mcp.md#call-a-tool) named `shipping_quote` calls the same service. Leave `src/bootstrap/composition.generated.ts` to Groot.

## Test both destinations

Replace the echo test in **`test/shipping-quote.test.mjs`**. The test imports compiled JavaScript. This is where you run the Effect and assert the returned value.

```javascript
import { test } from "node:test"
import assert from "node:assert/strict"
import * as Effect from "effect/Effect"
import { QuoteService } from "../dist/modules/shipping/app/quote.js"

test("shipping quote by destination", async () => {
  const service = await Effect.runPromise(QuoteService)
  assert.equal(await Effect.runPromise(service.execute("local")), "USD 5.00")
  assert.equal(await Effect.runPromise(service.execute("regional")), "USD 12.00")
})
```

Stop the server with **Ctrl+C** in the first terminal. From `shipping-ts/` run the native tests, then check and package the whole project.

```sh
npm test
groot test
groot build
```

The package includes `dist/app/index.js`. Keep the entire `dist/app/` directory together when you [deploy](build.md).

## Explore the project

- [Domain rules](domain.md) moves the price into a pure function and demonstrates an architecture check.
- [Project structure](project-layout.md) maps the generated files to their responsibilities.
- [Services](services.md) explains Effect acquisition and execution.
- [HTTP routes](http.md) adds another endpoint for the same quote.
- [MCP tools](mcp.md) walks through a real tool call.
