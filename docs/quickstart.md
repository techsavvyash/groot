---
title: "00 · Quickstart"
---

# Scaffold a microservice

Install the CLI and both language tools together on Unix. Have Git, Go 1.25 or newer, Node.js 22.19 or newer, npm and tar available. Run the installer from a [Groot checkout](https://github.com/techsavvyash/groot). It builds the specified committed revision. You can replace `HEAD` with a reviewed commit ID.

```sh
git clone https://github.com/techsavvyash/groot.git
./groot/scripts/install.sh --prefix "$HOME/.local" --revision HEAD
export PATH="$HOME/.local/bin:$PATH"
groot version --json
```

Keep `bin/groot` and `lib/groot` together under the prefix. After installation the source checkout is optional. To change the installed revision, rerun the installer with a different `--revision`. Verify the selected toolkit with `groot version --json`.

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
| Run from `dist/app` | `./service` | `node index.js` |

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

## Share a project

Commit `.groot/runtime/`, including its manifest, and your language lockfiles. The Go starter points its module replacement at the project-local Go runtime. The TypeScript starter points its `file:` dependency at the compiled runtime in the same project. On a fresh checkout use `npm ci` for TypeScript, then `groot wire`, `groot check`, `groot test`, `groot build` and `groot doctor` in either language. Do not commit `.groot/live.json`, credentials or `config/local.yaml`.

The [installation test](https://github.com/techsavvyash/groot/blob/main/tests/delivery/install.py) moves the installed toolkit, makes the original checkout unavailable, and rebuilds both applications from their Git-tracked files. To work on the framework itself, pass `--framework /absolute/path/to/groot` to `groot new` or set `GROOT_FRAMEWORK` to keep a dependency on that checkout. Unset the variable to return to the default pinned runtime.

## Upgrade a pinned runtime

Keep the last tested source revision, including the runtime manifest and lockfiles, in version control. Reinstall the desired Groot toolkit and run these commands inside the service.

```sh
groot version --json
groot runtime update --dry-run --json
groot runtime update --expect ID
```

Substitute the returned plan ID. An incompatible runtime interface version, edited pinned file or stale plan prevents the update. The preview stages the new runtime and checks a native build or typecheck before listing changes. A different toolkit revision with a compatible runtime interface can inspect the existing bundle. The toolkit revision records where the files came from.

For TypeScript, reinstall the reviewed dependencies with `npm ci`. Run `groot wire`, `groot check`, `groot test`, `groot build` and `groot doctor`. Review the complete diff. To roll back, restore the tested application revision with its runtime files and dependency locks, select the earlier toolkit and repeat the checks. A runtime upgrade does not migrate a database.

## Current limits

Go checks active production imports, static registrations and Wire drift. TypeScript checks provider declarations and native types. Its default operation accepts a string and returns a string. Keep `.groot.json` and `.groot-generated.json` under version control. Edit [native application and transport declarations](generation.md) and run `groot wire` to refresh the generated composition. Editing the bookkeeping files alone cannot register an operation.

This introductory service uses no authentication or durable storage. Keep it on loopback. Separate [provider selection](providers.md) from data migration.
