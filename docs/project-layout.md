---
title: "Project structure"
---

# Find the right file

Start with the [Go](quickstart-go.md) or [TypeScript](quickstart-typescript.md) shipping service. Both projects use the same boundaries. When the price changes, edit the application service. When a client needs a different JSON field, look in its inbound adapter.

## Follow one request

```text
POST /v1/shipping/quote     shipping_quote tool
          │                         │
     HTTP adapter              MCP adapter
          └──────────┬──────────────┘
                Quote port
                     │
                Quote service
```

The shipping example needs no store. Add a [Rates port](ports.md#outbound-ports) and [adapter](adapters.md) when prices come from an external source.

## Open the module

Go keeps this feature in `internal/shipping/`. Effect TypeScript uses `src/modules/shipping/`. Paths in this table are relative to those two directories.

| Responsibility | Go | Effect TypeScript |
| --- | --- | --- |
| [Service](services.md) | `app/quote.go` | `app/quote.ts` |
| [Domain rule](domain.md) (optional) | `domain/price.go` | `domain/price.ts` |
| [Inbound port](ports.md) | `ports/inbound/quote.go` | `ports/inbound/quote.ts` |
| [Module entry](modules.md) | `module.go` | `module.ts` |
| [HTTP adapter](http.md) | `adapters/inbound/httpapi/quote.go` | `adapters/inbound/http/registrations.ts` |
| [MCP adapter](mcp.md) | `adapters/inbound/mcp/quote.go` | `adapters/inbound/mcp/registrations.ts` |

A simple TypeScript operation can use a registration alone. A custom operation also has a handler file. Go's split layout puts providers in `services.go`. TypeScript's compact layout keeps them in `module.ts`. You can [switch layouts](modules.md#split-a-growing-module).

## Open the application

| Task | Go | Effect TypeScript |
| --- | --- | --- |
| Register a module | `internal/bootstrap/application.go` | `src/bootstrap/application.ts` |
| Declare available transports | `internal/bootstrap/transports.go` | `src/bootstrap/transports.ts` |
| Run a focused test | `go test ./internal/shipping/app` | `npm test` |
| Find the entry point | `cmd/service/` | `src/index.ts` |

Start with `groot inspect module shipping --json` to find the owning source files. Use `groot wire` after changing registrations or providers. Groot regenerates `cmd/service/wire.go` and `cmd/service/wire_gen.go` in Go or `src/bootstrap/composition.generated.ts` in TypeScript.

## What belongs in Git

The list below assumes [the version 2 project layout](quickstart.md#project-files-and-cleanup). If you created your project with v0.4.0 or earlier, keep the original manifests and generator files in Git until you [migrate](quickstart.md#upgrade-an-existing-project).

- Commit `groot.yaml`, source, tests, generated wiring, dependency lockfiles and shared `config/default.yaml`.
- Commit `.groot/state.json` and the pinned `.groot/runtime/` if present. The former records ownership hashes. The latter lets teammates use the same runtime.
- When tracking contracts, commit `api/openapi.json` and `api/mcp.json` together.
- Keep `.env`, `config/local.yaml`, `node_modules/`, `dist/` and `.groot/tmp/` out of Git.

Run `groot clean --dry-run` before clearing temporary state. Removing the entire `.groot/` directory also removes build inputs.

## Go from source to a running process

```sh
groot wire
groot check
groot test
groot build
groot doctor
```

The [build guide](build.md) explains how to run the resulting `dist/app/` independently.
