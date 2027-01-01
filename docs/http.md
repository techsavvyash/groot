---
title: "HTTP routes"
---

# Expose an HTTP route

Use a route to translate an HTTP request into a call to an inbound port. The router owns the method, path and payload. The application owns the result.

## Use the default route

In a project with the `shipping/quote` [service](services.md) and no HTTP adapter yet, run the following. Both quickstarts have already done this step.

```sh
groot generate http shipping/quote
groot wire
groot routes
```

You should see `POST "/v1/shipping/quote" route:shipping/quote`. Start `groot dev` and send JSON from a second terminal.

```sh
curl -fsS http://127.0.0.1:8080/v1/shipping/quote \
  -H 'Content-Type: application/json' \
  -d '{"value":"local"}'
```

A new service echoes `local`. After the quickstart edit it returns `{"result":"USD 5.00"}`. The URL and input stay the same.

## Choose another path

Stop the server. Give the same `Quote` port a second public operation with its own name and path. Run the command with `--dry-run` first if you want to review the affected files.

```sh
groot generate http shipping/price --uses Quote \
  --method POST --path /v2/shipping/price
groot wire
groot routes
groot check
```

The list now includes `POST /v2/shipping/price` and the original `POST /v1/shipping/quote`. The first argument names the adapter operation. `--uses Quote` chooses its dependency. No second quote implementation is needed.

## Where the route lives

**Go.** Open `internal/shipping/adapters/inbound/httpapi/price.go`. The Huma operation describes the method, path and operation ID. The input and output structs supply the schema. The handler calls the injected `inbound.Quote`.

**TypeScript.** Open `src/modules/shipping/adapters/inbound/http/registrations.ts`. A basic registration can use the generated envelope. A custom handler in the same directory can export `Input`, `Output`, `Metadata` and `handle`. The [typed HTTP example](contracts.md#typed-http-and-mcp-operations) shows how to define the payload with Effect Schema.

For different addresses by environment, use [configuration-backed routes](configuration.md#startup-route-paths-and-tool-names) and inspect them with `groot routes --env test --json`.

## Verify the public surface

```sh
groot openapi --json
```

For a project with previously exported contracts, a new route changes the API. [Review and export the change](openapi.md#track-a-contract) before committing. Use [validation](validation.md) to reject malformed input and [public errors](errors.md) for expected business failures.
