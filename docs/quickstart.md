---
title: "00 · Quickstart"
---

# Scaffold a microservice

Start from a [Groot checkout](https://github.com/techsavvyash/groot). Use Go 1.25 or newer for the CLI. TypeScript also needs Node.js 22.19 or newer and npm. Keep the checkout available while developing. Both starters reference local runtime packages.

```sh
git clone https://github.com/techsavvyash/groot.git
cd groot
go build -o ./groot ./cmd/groot
export PATH="$PWD:$PATH"
# For the TypeScript backend
npm ci
npm run build
cd ..
```

## Choose a language

Run **one** of these commands from outside the Groot workspace. The default is Go.

```sh
groot new shipping --lang go
# or
groot new shipping --lang typescript
```

## Add the first capability

```sh
cd shipping
groot generate service shipping/quote
groot generate http shipping/quote
groot generate mcp shipping/quote
groot inspect --json
groot dev
```

Inspection reads the module's declarations and prints [IR 1.0](ir-v1.md). Use `groot inspect --full --json` for [IR 2.0](ir-v2.md). To preview the same feature before writing files, use [generation plans](planning.md). The development command starts the application on `127.0.0.1:8080`. Set `GROOT_ADDR` to choose another loopback address. Leave `groot dev` running while editing the service. It switches to the new revision after a successful build and health check.

In a second terminal, check health, the contract and a request.

```sh
curl -fsS http://127.0.0.1:8080/healthz
curl -fsS http://127.0.0.1:8080/openapi.json
curl -fsS http://127.0.0.1:8080/v1/shipping/quote \
  -H 'Content-Type: application/json' -d '{"value":"parcel"}'
```

The last command returns `{"result":"parcel"}`. Connect a Streamable HTTP MCP client to `http://127.0.0.1:8080/mcp` and call `shipping_quote` with the same input. Both transports share the service. Replace the echo in the application file below.

| | Go | TypeScript |
| --- | --- | --- |
| Business logic | `internal/shipping/app/quote.go` | `src/modules/shipping/app/quote.ts` |
| Composition | Explicit providers and Wire | Effect Context and Layers |
| Before checking a changed graph | `groot wire` | `groot wire` |
| Check and build | `groot check` then `groot build` | `groot check` then `groot build` |
| Run compiled output | `./service` | `node dist/index.js` with installed dependencies |

See [Generate a feature and ship it](generation.md) for split declarations, grouped controllers, standalone handlers and a portable build under `dist/app`.

## Change a rule while serving traffic

In the service implementation, replace the echo with a string prefix. For Go, return `"quoted-" + value, ctx.Err()`. For TypeScript, return `Effect.succeed("quoted-" + value)` inside the operation. Repeat the request and look for `quoted-parcel`. Update the service tests when changing the rule.

The development server prepares a candidate separately and keeps the current address stable. A compile error or startup failure leaves the last healthy service running. Correct the source and save again. The [developer reload test](https://github.com/techsavvyash/groot/blob/main/tests/delivery/dev.py) exercises both failures, recovery and shutdown on Unix. Go MCP stdio runs as a single process without HTTP proxying.

Run `groot wire` before committing changed declarations. The development server uses a temporary build, so a working dev server alone does not mean the tracked generated files are current. Keep `.groot-wire.json` together with the generated Go injector files. The CLI verifies their hashes before writing and stops if someone has edited them.

## Configuration and tests

`groot.yaml` records project preferences. `config/default.yaml` holds shared deployment defaults. Keep `config/local.yaml` private. Add [typed keys](configuration.md) in the module, then run these from the service root.

```sh
groot config sync
groot config validate --env test
groot test
```

## Current limits

Go checks active production imports, static registrations and Wire drift. TypeScript checks provider declarations and TypeScript types. Its starter exposes a simple string input and result. Keep its `.groot.json` and `.groot-generated.json` files under version control. The generator owns the TypeScript module and entry point and stops when those files have been manually changed.

Both starters are for local development. Moving a project may require updating the runtime path in `go.mod` or `package.json`. Separate [provider selection](providers.md) from data migration. The example uses no authentication or durable storage. See [modules and providers](providers.md) for the design.
