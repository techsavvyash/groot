---
title: "Controllers and handlers"
---

# Compose a handler

An independent handler is enough when one operation calls one service. A controller groups related transport operations. Both depend on ports, so a controller can use two services without moving HTTP or MCP into the application.

## Start with one handler

The [Go](quickstart-go.md) and [Effect](quickstart-typescript.md) quickstarts use an independent `shipping/quote` route. Its only dependency is `Quote`. Keep it in place for this example.

## Combine two operations

Add a second service and two adapters to that same module. Run these commands once in the shipping project.

```sh
groot generate service shipping/tax
groot generate http shipping/compare --uses Quote,Tax \
  --controller Estimates --method POST --path /v2/shipping/compare
groot generate mcp shipping/compare --uses Quote,Tax \
  --controller Estimates --name compare_shipping
groot wire
groot check
```

The HTTP adapter exposes `POST /v2/shipping/compare`. MCP exposes `compare_shipping`. Both have access to `Quote` and `Tax`. Their protocols can evolve separately.

## Try the composition

Start `groot dev`. From a second terminal, run the request.

```sh
curl -fsS http://127.0.0.1:8080/v2/shipping/compare \
  -H 'Content-Type: application/json' \
  -d '{"value":"local"}'
```

The generated comparison handler calls the ports in declaration order. After the quickstart, the first returns the price and the new `Tax` service still echoes its input.

```json
{"results":["USD 5.00","local"]}
```

If both services are untouched, both results will be `local`. There is no tax calculation yet. Put that rule in the tax service and test it there.

## Find the controller

| Language | HTTP folder inside the module | Files |
| --- | --- | --- |
| Go | `adapters/inbound/httpapi/` | `controller_estimates.go` and `compare.go` |
| TypeScript | `adapters/inbound/http/` | `estimates.controller.ts`, `compare.ts` and `registrations.ts` |

Look in `adapters/inbound/mcp/` for the corresponding tool. The controller groups operations for one transport. If every caller must perform the same calculation or enforce the same transaction, put it in a [service](services.md) and let each adapter call it.
