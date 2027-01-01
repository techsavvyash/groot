---
title: "01 · Quickstart"
---

# Scaffold a microservice

## Install Groot

Choose one of the following commands. Both install a single executable with the same starters and runtime sources. You can run either command outside a Groot checkout.

### Using curl

The installer supports macOS and Linux on arm64 and x86-64.

```sh
curl -fsSL https://groot.techsavvyash.dev/install.sh | sh
```

The [installer](https://github.com/techsavvyash/groot/blob/main/scripts/install-binary.sh) checks the [release binary](https://github.com/techsavvyash/groot/releases/latest) with `sha256sum` or `shasum` before installing it. It looks for a writable directory on your PATH in this order — `~/.local/bin`, `~/go/bin`, then `/usr/local/bin`. It falls back to `~/.local/bin` and prints the PATH command if needed. Set `GROOT_INSTALL_DIR` in the environment of `sh` to choose another directory. No shell profile is edited.

### Using Go

With Go 1.25 or newer, run the following command.

```sh
go install github.com/techsavvyash/groot/cmd/groot@latest
```

For a repeatable install, replace `@latest` with a release tag such as `@v0.4.0`. Add the directory reported by `go env GOBIN` to your PATH. If it is empty, Go uses the first GOPATH entry's `bin` directory, usually `$HOME/go/bin`.

This guide follows the `main` branch. If `groot help` does not list `groot clean` and `groot project migrate`, install the current development version with Go 1.25+ to use the version 2 project layout.

```sh
go install github.com/techsavvyash/groot/cmd/groot@main
```

### Check your installation

```sh
command -v groot
groot version --json
groot templates
```

Use Go 1.25+ for Go services or Node.js 22.19+ and npm for Effect TypeScript. The TypeScript tools are prepared with npm on first use and cached per toolkit revision. Go projects can run without Node.js. With the curl install, TypeScript projects can run without Go. For the optional [Heimdall example](heimdall.md), use Node.js 24+.

On Apple silicon, use a native `linux/arm64` container for Docker. We saw intermittent startup failures when forcing a Linux x86-64 binary through emulation. The Go project tracks [similar failures under Docker on ARM Macs](https://github.com/golang/go/issues/76985).

If you already know the required ports, adapters, HTTP routes and MCP tools, [create a service from a reviewed groot.yaml](planning.md). The walkthrough below shows how to add them individually.

## Upgrade the CLI

Run this from any directory on macOS or Linux (arm64 or x86-64), whether you used curl, `go install`, a GitHub download or the source installer.

```sh
groot upgrade
```

To preview the update, run `groot upgrade --check`. It fetches the [release metadata](https://groot.techsavvyash.dev/cli/latest.json) and shows your version, the latest stable version and the resolved executable path. `--dry-run` is an alias for `--check`. For scripts, use `groot upgrade --check --json` and read `status` (`available`, `current` or `ahead`). After a successful update, `groot upgrade --json` reports `upgraded` with the previous and current versions.

Groot downloads the standalone binary, checks its SHA-256 and runs its version command before replacing the executable. You need write access to the installation directory and ownership of the executable. Symlinks keep pointing at the same path. If you have several installations, run each by its full path. A current or newer version stays in place.

Upgrading a Go or source build switches that executable to the standalone release. The upgrade needs no Go, Node.js or Git installation. Any older `lib/groot` source trees remain on disk. Each service keeps its own runtime until you [update it separately](#upgrade-a-pinned-runtime).

**Coming from v0.1.0?** That version predates the command. Repeat the [curl or Go installation](#install-groot) once, using the same installation directory. For a manually downloaded v0.1.0 release named `groot`, set `GROOT_INSTALL_DIR` to its directory when running the installer. For an older source build, rerun the source installer from an updated checkout. Confirm the active copy with `command -v groot` and `groot version`.

## Run a complete example

To start with typed endpoints, a working business rule and tests, choose a [Books Preview](books-preview.md) starter. Both use an in-memory catalog until you select PostgreSQL.

```sh
groot templates
groot new books-go --template books --lang go
groot new books-ts --template books --lang typescript
```

From either directory, run `groot dev`. To serve both at once, use `GROOT_ADDR=127.0.0.1:8081 groot dev` for the second service. The walkthrough includes the same pricing change in each project and a comparison client for both transports.

## Choose a language

Run **one** of these commands from outside the Groot workspace. The default is Go.

```sh
groot new shipping --lang go
# or
groot new shipping --lang typescript
```

On Linux and macOS, a normal pinned install prepares the service in a private directory. It runs native setup, verifies the runtime and publishes the completed directory only if the name is still available. A failed Go or npm setup leaves the name available for a retry. A project using an unpinned local framework is created directly.

The new `README.md` and `AGENTS.md` describe the module layout, generator previews, wiring and native checks for your chosen language. Commit both with the project.

## Add the first capability

```sh
cd shipping
groot generate service shipping/quote
groot generate http shipping/quote
groot generate mcp shipping/quote
groot inspect --json
groot dev
```

Inspection reads the module's declarations and prints [IR 1.0](ir-v1.md). Use `groot inspect --full --json` for [IR 2.0](ir-v2.md). To preview the same feature before writing files, use [generation plans](planning.md). The development command starts the application on `127.0.0.1:8080`. Set `GROOT_ADDR` to choose another loopback address. Leave `groot dev` running while editing the service. It keeps the previous revision active until the new build responds successfully on `/readyz`, including checks for declared dependencies.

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

Run `groot wire` before committing changed declarations. The development server uses a temporary build, so a working dev server alone does not mean the tracked generated files are current. Commit `.groot/state.json` with the generated files. Groot checks their hashes before replacing them and reports conflicting edits.

If a web client runs on another origin, [configure CORS and host middleware](hosting.md#use-a-separate-browser-origin) in the application bootstrap. [Per-route limits](hosting.md#set-limits-per-route) let attachment uploads use a larger budget. To plan future work in an existing PostgreSQL transaction, [schedule the first outbox delivery](migrations.md#schedule-a-reminder).

## Configuration and tests

`groot.yaml` records project preferences and the optional [generation plan](planning.md). `config/default.yaml` holds shared deployment defaults. Keep `config/local.yaml` private. Add [typed keys](configuration.md) in the module, then run these from the service root.

```sh
groot config sync
groot config validate --env test
groot test
```

## Project files and cleanup

Go and TypeScript use the same project layout. Edit the manifest and your native source. Groot maintains the files below `.groot/`.

```text
groot.yaml                Project settings and an optional plan
.groot/
  state.json              Generator metadata and ownership hashes
  runtime/                Pinned runtime for portable projects
  tmp/                    Ignored, safe to remove with groot clean
    staging/              Working copies and build intermediates
    live.json             Local observations from groot dev
config/
  default.yaml            Shared deployment values
  local.yaml              Private overrides
```

The manifest uses version 2. Generator state has its own format version, currently 1. It records the hashes of files Groot manages. TypeScript also keeps operations, provider families, port bindings, adapters and error declarations there. Restore missing state from Git before regenerating code.

Stop `groot dev` before cleanup. The preview and cleanup commands also accept `--json`.

```sh
groot clean --dry-run
groot clean
```

Cleanup removes only `.groot/tmp/`. It preserves source, generator state, pinned runtimes, configuration, API snapshots, installed dependencies and `dist/`. Running it again is safe. It refuses a symlink in place of `.groot/` or `tmp/`.

## Upgrade an existing project

Projects with a version 1 manifest and separate generator files remain readable. Use a CLI that includes `groot project migrate`. From the project root, review the affected paths, migrate and verify the result.

```sh
groot project migrate --dry-run
groot project migrate
groot wire
groot check
git status --short
```

The migration folds a matching `application.yaml` into `groot.yaml` under `plan`, consolidates the old `.groot*.json` files into `.groot/state.json` and updates `.gitignore`. It moves an existing development snapshot into `.groot/tmp/`. It preserves ownership hashes, including the original hashes of customized files. A second run reports no changes.

If two plans conflict or a metadata file has been edited, resolve the reported conflict before retrying. Review and commit the file changes together. Update the CLI in CI and on teammates' machines before using the new layout. Database migrations use the separate [storage commands](migrations.md).

## Share a project

Commit `groot.yaml`, `.groot/state.json`, `.groot/runtime/` and your language lockfiles. The Go starter points its module replacement at the project-local Go runtime. The TypeScript starter points its `file:` dependency at the compiled runtime in the same project. On a fresh checkout use `npm ci` for TypeScript, then `groot wire`, `groot check`, `groot test`, `groot build` and `groot doctor` in either language. Keep `.groot/tmp/`, credentials and `config/local.yaml` out of Git.

The [installation test](https://github.com/techsavvyash/groot/blob/main/tests/delivery/install.py) moves the installed toolkit, makes the original checkout unavailable, and rebuilds both applications from their Git-tracked files. For a basic starter, pass `--framework /absolute/path/to/groot` to `groot new` or set `GROOT_FRAMEWORK` to keep a dependency on that checkout. Add `--pin-runtime` to vendor the local runtime. The [Books template](books-preview.md) always vendors the selected runtime, including when you choose a local framework. Unset the variable to use the installed toolkit by default.

## Upgrade a pinned runtime

Keep the last tested source revision, including the runtime manifest and lockfiles, in version control. Run `groot upgrade` for the latest CLI or install a specific tag. Upgrading the CLI leaves the service’s pinned runtime alone. From the service directory, review and apply the runtime update separately.

```sh
groot version --json
groot runtime update --dry-run --json
groot runtime update --expect ID
```

Substitute the returned plan ID. An incompatible runtime interface version, edited pinned file or stale plan prevents the update. The preview stages the new runtime and checks a native build or typecheck before listing changes. A different toolkit revision with a compatible runtime interface can inspect the existing bundle. The toolkit revision records where the files came from.

For TypeScript, reinstall the reviewed dependencies with `npm ci`. Run `groot wire`. For tracked APIs, run `groot contracts check`. If it reports drift, run `groot contracts export` and review `git diff -- api` before accepting the new contract. For example, review the [validation fields and error detail schemas](contracts.md#public-failures) on an existing Books service. If you use [Heimdall](heimdall.md#upgrade-an-existing-application), check your permission map and the security requirements on each operation.

Run `groot check`, `groot test`, `groot build` and `groot doctor`. Review the complete diff. To roll back, restore the tested application revision with its runtime files and dependency locks, select the earlier toolkit and repeat the checks. A runtime upgrade does not migrate a database.

## What the CLI verifies

Go checks active production imports, static registrations and Wire drift. TypeScript checks provider declarations, the application bootstrap, port capabilities and native types. The introductory quote takes a string. For a typed operation, use [a handler with an explicit port](generation.md) and review the derived public fields. Edit native declarations and run `groot wire` to refresh the composition.

This introductory service uses no authentication or durable storage. Keep it on loopback. Separate [provider selection](providers.md) from data migration.
