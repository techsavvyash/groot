---
title: "Testing"
---

# Test a service

Start with the business rule. Then verify the adapter and the packaged service. A test that calls a port directly can tell you the price is right. A request to the running route also verifies the serialization and registration.

## Run a focused test

From a shipping project, choose your native runner.

### Go

```sh
go test ./internal/shipping/app -run TestQuote -count=1
```

Open `internal/shipping/app/quote_test.go`. Construct `NewQuote()` directly and pass a context. The [complete test](quickstart-go.md#test-both-destinations) checks two destinations without a listener.

### Effect TypeScript

```sh
npm run build
node --test test/shipping-quote.test.mjs
```

The test imports compiled JavaScript from `dist/`. Rebuild after an edit, or use `npm test` to build and run the suite. The [complete test](quickstart-typescript.md#test-both-destinations) acquires the Effect service and runs both prices.

## Check the application

```sh
groot wire
groot check
groot test
```

Use `wire` when changing declarations. In CI, start with `groot check` on the committed tree so stale wiring fails before any regeneration. Run [`groot contracts check`](openapi.md#track-a-contract) if your project tracks exported contracts.

Try a valid quote and an [invalid field](validation.md) over HTTP. Then [call the tool](mcp.md#call-a-tool) to verify that the other transport reaches the same service.

## Test a provider

For the [shipping storage example](adapters.md), begin with the in-memory candidate.

```sh
groot test --provider shipping/catalog=memory
```

To exercise every candidate, set up the dependencies for each one, apply migrations to a disposable database and run `groot test --all-providers`. For the generated shipping adapter the connection setting is `GROOT_SHIPPING__POSTGRES__DSN`. Write a test that actually reads or writes through the adapter. A unit test that supplies a fake cannot verify a PostgreSQL connection.

The **Books** example has a different family and explicit integration tests. Run these from a Books project.

```sh
groot test --provider invoices/catalog=memory
```

After [preparing its catalogue](books-preview.md#6-switch-to-postgresql), supply `GROOT_TEST_POSTGRES` for the Books test connection and run `groot test --provider invoices/catalog=postgres`.

## Verify a build

```sh
groot build
groot doctor --json
```

Look for `"valid": true`. Then [start the packaged app](build.md#run-the-package) from its own directory and repeat a real request.
