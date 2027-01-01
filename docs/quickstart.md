---
title: "Install and try Books"
---

# Install Groot and try Books

Get a working invoice preview from one HTTP request. The Books template includes the business rule, HTTP routes, MCP tools and an in-memory catalog. **No database or framework checkout is needed.**

Prefer an empty project? After installation, follow the [Go quickstart](quickstart-go.md) or [Effect TypeScript quickstart](quickstart-typescript.md).

## Install Groot

Choose **one** installation method. Both install the latest stable CLI for Go and Effect TypeScript. Already have Groot? Run [`groot upgrade`](#upgrade-the-cli) to update the active installation.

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

For a repeatable install, replace `@latest` with a release tag such as `@v0.5.0`. Add the directory reported by `go env GOBIN` to your PATH. If it is empty, Go uses the first GOPATH entry's `bin` directory, usually `$HOME/go/bin`.

### Check your installation

```sh
command -v groot
groot version --json
groot templates
```

Look for `cliVersion` **v0.5.0 or later** and the `books` template. This version includes the [version 2 project layout](#project-files-and-cleanup), `groot clean`, `groot project migrate` and [`groot build --provider`](provider-switching.md#choose-at-build-time). If the version is older after upgrading, [check which executable your shell uses](troubleshooting.md#command-not-found-or-wrong-version).

Use Go 1.25+ for Go services or Node.js 22.19+ and npm for Effect TypeScript. The TypeScript tools are prepared with npm on first use and cached per toolkit revision. Go projects can run without Node.js. With the curl install, TypeScript projects can run without Go. For the optional [Heimdall example](heimdall.md), use Node.js 24+.

## Run a complete example

From a directory where you keep projects, choose **one** starter. Both create a folder named `books`. Use a different name for a second copy.

### Go

```sh
groot new books --template books --lang go
cd books
groot dev
```

### Effect TypeScript

```sh
groot new books --template books --lang typescript
cd books
groot dev
```

Wait for the service to start. Leave the first terminal open and send a request from **a second terminal**.

```sh
curl -fsS http://127.0.0.1:8080/v1/invoices/preview \
  -H 'Content-Type: application/json' \
  -d '{"quantity":12,"unit_price_paise":10000}'
```

```json
{"subtotal_paise":120000,"discount_paise":6000,"total_paise":114000}
```

Twelve items at ₹100 each qualify for a 5% discount. The result is ₹1,140. The API uses integer paise. Try `"quantity":1` and expect a zero discount. The request previews a price without issuing an invoice.

If port 8080 is busy, use `GROOT_ADDR=127.0.0.1:8081 groot dev` and change the port in the request. Stop the server with **Ctrl+C**.

## Choose a language

| What you want to try | Where to start |
| --- | --- |
| Create a service in Go | [Go quickstart](quickstart-go.md) |
| Create a service in Effect TypeScript | [TypeScript quickstart](quickstart-typescript.md) |
| Edit the discount and call an MCP tool | [Books tutorial](books-preview.md) |
| Describe a project before creating files | [Plan from YAML](planning.md) |

## Add the first capability

The [service guide](services.md) generates a private operation. Attach [HTTP](http.md) or [MCP](mcp.md) independently. See [project structure](project-layout.md) for editable files and generated output.

## Change a rule while serving traffic

Keep `groot dev` running and edit the application service. The host switches after the new revision passes readiness. [Development mode](development.md) explains how to tell which version is responding.

## Configuration and tests

Start with [typed configuration](configuration.md) for settings and [testing](testing.md) for business rules, route contracts and provider selection.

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

Groot v0.5.0 can still read projects created by v0.4.0 and earlier. Updating the CLI leaves your files and pinned runtime in place. To adopt the new layout, stop `groot dev` and save your changes in version control. From the project root, review the affected paths, migrate and verify the result.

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

## Upgrade the CLI

Run this from any directory on macOS or Linux (arm64 or x86-64), whether you used curl, `go install`, a GitHub download or the source installer.

```sh
groot upgrade
groot version
```

To preview the update, run `groot upgrade --check`. It fetches the [release metadata](https://groot.techsavvyash.dev/cli/latest.json) and shows your version, the latest stable version and the resolved executable path. `--dry-run` is an alias for `--check`. For scripts, use `groot upgrade --check --json` and read `status` (`available`, `current` or `ahead`). After a successful update, `groot upgrade --json` reports `upgraded` with the previous and current versions.

Groot downloads the standalone binary, checks its SHA-256 and runs its version command before replacing the executable. You need write access to the installation directory and ownership of the executable. Symlinks keep pointing at the same path. If you have several installations, run each by its full path. A current or newer version stays in place.

Upgrading a Go or source build switches that executable to the standalone release. The upgrade needs no Go, Node.js or Git installation. Any older `lib/groot` source trees remain on disk. Each service keeps its own runtime until you [update it separately](#upgrade-a-pinned-runtime).

**Coming from v0.1.0?** That version predates the command. Repeat the [curl or Go installation](#install-groot) once, using the same installation directory. For a manually downloaded v0.1.0 release named `groot`, set `GROOT_INSTALL_DIR` to its directory when running the installer. For an older source build, rerun the source installer from an updated checkout. Confirm the active copy with `command -v groot` and `groot version`.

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

Run `groot check` before committing and `groot doctor` after packaging. See the [command reference](cli.md) for the difference and [troubleshooting](troubleshooting.md) for recovery steps.
