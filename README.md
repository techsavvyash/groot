# Groot

Build microservices in Go and Effect TypeScript with hexagonal architecture. Define your domain and ports. Groot wires the adapters and checks that transport and storage dependencies stay out of your business logic.

**[Homepage](https://groot.techsavvyash.dev/)** · [Install](docs/quickstart.md) · [Go quickstart](docs/quickstart-go.md) · [TypeScript quickstart](docs/quickstart-typescript.md) · [Live documentation](https://groot.techsavvyash.dev/documentation) · [Generate and ship](docs/generation.md) · [Public IR 2.0](docs/ir-v2.md)

## Install Groot

On macOS or Linux (arm64 or amd64), download a [release binary](https://github.com/techsavvyash/groot/releases/latest) and verify its checksum in one step.

```sh
curl -fsSL https://groot.techsavvyash.dev/install.sh | sh
```

Or install with Go 1.25+.

```sh
go install github.com/techsavvyash/groot/cmd/groot@latest
```

Run `groot version` to check your installation. Both methods install one binary with the starters included. Go projects need Go 1.25+. Effect TypeScript projects need Node.js 22.19+ and npm. See the [installation guide](docs/quickstart.md#install-groot) for PATH setup and version pinning.

Groot v0.5.0 introduced the [single-manifest layout](docs/quickstart.md#project-files-and-cleanup), `groot clean` and [build-time provider selection](docs/provider-switching.md#choose-at-build-time). If you have an older project, [preview its migration](docs/quickstart.md#upgrade-an-existing-project) after updating the CLI.

## Upgrade Groot

From any directory, run the same command for curl, `go install`, downloaded binaries and source installs.

```sh
groot upgrade
```

Use `groot upgrade --check` to preview the version and executable path. Groot installs the verified standalone release at that path. Each service keeps its pinned runtime. If you have v0.1.0, [repeat your original install once](docs/quickstart.md#upgrade-the-cli) to get the command.

## Compare a working service in two languages

[Books Preview](docs/books-preview.md) calculates invoice totals and splits them into instalments. Open [`books-go`](examples/books-go) for Go or [`books-ts`](examples/books-ts) for Effect TypeScript. Each is a complete Groot project with its own configuration, tests and API snapshots.

Follow the [checkout instructions](examples/README.md) to run either project. To compare two fresh projects, run this from the Groot checkout with Groot, Go, Node.js and Python 3.9+ installed. It builds temporary services, compares their HTTP and MCP results and cleans up on exit.

```sh
python3 tests/books/parity.py --cli "$(command -v groot)"
```

To compare [Heimdall authentication and authorization](docs/heimdall.md), run the protected example with Node.js 24+ and the current toolkit. It uses the official test SDKs and disposable projects.

```sh
python3 tests/heimdall/check.py --cli "$(command -v groot)" --installed --transport-options
```

To keep editable projects, run these commands outside the checkout.

```sh
groot templates
groot new books-go --template books --lang go
groot new books-ts --template books --lang typescript
```

Run `groot dev` from `books-go` and `GROOT_ADDR=127.0.0.1:8081 groot dev` from `books-ts` in separate terminals. From this checkout run `node examples/compare.mjs` to call the HTTP endpoints and MCP tool on both servers. Both start in memory and include the same PostgreSQL migration.

## Scaffold a service

From a directory outside the checkout, run the steps below. For an Effect project, use `groot new shipping --lang typescript` in the first step.

```sh
groot new shipping --lang go
cd shipping
groot generate service shipping/quote
groot generate http shipping/quote
groot generate mcp shipping/quote
groot wire
groot check
groot dev
```

POST `{"value":"example"}` to `http://127.0.0.1:8080/v1/shipping/quote` with `Content-Type: application/json`. Both handlers call the same editable starter service. Change the rule in `internal/shipping/app/quote.go` or `src/modules/shipping/app/quote.ts`. Run `groot openapi` and `groot mcp tools` to inspect each public contract.

For a browser front end, [configure CORS and host middleware](docs/hosting.md#use-a-separate-browser-origin) and [set upload limits per route](docs/hosting.md#set-limits-per-route). For reminders and scheduled notifications, [enqueue an event for a future instant](docs/migrations.md#schedule-a-reminder) in the same transaction as the business write.

Already know the architecture? Save [the payments example](tests/planning/payments.yaml) as `groot.yaml` in an empty directory. Choose a language, run `groot plan`, review the files, then run `groot apply --expect PLAN_ID` with the displayed identifier. A [larger declaration](tests/planning/repository.yaml) includes shared instances, alternate storage providers and independent transport handlers. See the [planning guide](docs/planning.md).

The new `README.md` and `AGENTS.md` include project-specific guidance for developers and coding agents. Commit `groot.yaml`, `.groot/state.json`, the pinned runtime in `.groot/runtime/` and dependency locks. Run `groot clean` to remove only `.groot/tmp/`. For an existing project, [preview the layout migration](docs/quickstart.md#upgrade-an-existing-project). On a fresh TypeScript checkout, run `npm ci`. For framework development you can opt in to using a local checkout with `--framework /path/to/groot` or `GROOT_FRAMEWORK`.

## Repository layout

| Directory | Responsibility |
| --- | --- |
| `cmd/groot`, `internal/cli` | Go executable, commands and diagnostic output |
| `backends/go` | Architecture checks, code generation, Wire and native builds |
| `runtimes/go` | Standalone Go module for HTTP, MCP, configuration and error handling |
| `backends/typescript` | Effect and TypeScript Compiler API workspace |
| `runtimes/typescript` | Independent Effect runtime workspace |
| `runtimes/typescript-storage` | Optional Effect SQL, outbox, transaction and read helpers |

Both languages can generate a [memory and PostgreSQL provider family](docs/migrations.md). A single startup setting selects one instance for every port in the family. Review schema changes separately with `groot migrate plan`.

Both backends use [Groot IR 1.0](docs/ir-v1.md) for explicit provider exports. [IR 2.0](docs/ir-v2.md) describes the application graph, contracts, configuration and authored evidence. See the [1.0 schema](spec/ir/v1/application.schema.json), [2.0 schema](spec/ir/v2/application.schema.json) and [conformance suite](tests/conformance/README.md).

## Develop Groot

From the repository root, use Go 1.25 or later. The workspace includes the CLI and the separate runtime module. Test both explicitly.

```sh
go test ./... ./runtimes/go/...
go vet ./... ./runtimes/go/...
go build -o ./groot ./cmd/groot
export PATH="$PWD:$PATH"
```

For framework development, use Node.js 24 or later and npm from the repository root. The official Heimdall SDK is a development dependency for the fixture tests. The default CLI installation omits it.

```sh
npm ci
npm run typecheck
npm test
npm run build
```

To verify both backends and run the live transport tests on Unix, use Python 3.9+ and install the [test dependencies](tests/requirements.txt) in a virtual environment.

```sh
python3 tests/conformance/check.py
python3 tests/config/check.py
GROOT_ACCEPTANCE=1 go test -count=1 -timeout 40m ./tests/acceptance
```

Run `./scripts/verify.sh --clean` for the full checkout test on Unix. Use `./scripts/verify.sh --published` to repeat it against the same revision cloned from GitHub in a temporary directory. For database tests, put PostgreSQL server tools on PATH or set `GROOT_PG_BINDIR`. Set `GROOT_VERIFY_POSTGRES=1` to require those tools. The [storage tests](tests/storage/README.md) start disposable, private clusters.

The [IR stability tests](docs/implementation.md#run-ir-fuzzing) replay regression cases during ordinary Go tests. Run `./scripts/fuzz-ir.sh 30s` to explore new inputs for 30 seconds per target, or `./scripts/fuzz-ir.sh 10000x FuzzRequestCompatibility` for a focused run. The TypeScript backend runs its seeded transport mutations in `npm test`.

## Build a CLI release

If the Go runtime changed, publish its nested module tag (`runtimes/go/vX.Y.Z`) first and update the root requirement and checksums with `GOWORK=off`. The development workspace continues to use the checkout. Regenerate the embedded archive after changes to either runtime, the TypeScript backend, the starter files or their dependency manifests.

```sh
go run ./internal/toolkit/cmd/pack
go test ./internal/toolkit/...
GOTOOLCHAIN=go1.26.12 python3 scripts/build-release.py v0.5.0 dist/v0.5.0 --update-installer
python3 tests/delivery/install_binary.py
node --test site/release-manifest.test.mjs
./site/build.sh
```

Use the intended tag and a new output directory. The build produces four binaries and `SHA256SUMS`. Omit `--update-installer` to compare a rebuild with the committed checksums. Commit the archive and installer pins with the release, tag that commit, then upload the files to its GitHub release. Verify the assets before deploying the site. The site publishes the same pins to `/install.sh` and `/cli/latest.json`. Run the [standalone and upgrade checks](docs/implementation.md#verify-a-standalone-release) after deployment.

## Commands and checks

Run commands from the service directory containing `go.mod` or the generated `package.json`. You can also run `plan` and `apply` from the parent directory of a new service.

| Command | Behavior |
| --- | --- |
| `groot templates --json` | List bundled starters and their supported languages. Use `--template books` with `groot new` to install a complete example. |
| `groot generate module shipping --layout compact` | Create a module. Use `groot refactor module shipping --layout split` as it grows. |
| `groot generate port outbound shipping/rates` | Create a service-owned storage port. |
| `groot generate adapter outbound shipping/memory --implements Rates` | Add an adapter for that port. |
| `groot generate service feature/name` | Create an inbound port, service and provider declaration. Add `--requires RateStore` for an outbound dependency. |
| `groot generate http feature/name` or `groot generate mcp feature/name` | Expose a service. Use `--uses Quote` for a separate handler, `--method` and `--path` for HTTP, or `--name` for MCP. |
| `groot generate error invoices/discount-limit --kind invalid --detail limit:integer` | Define a [public error](docs/contracts.md#public-failures) with a typed limit. Use `not_found`, `conflict` and `precondition_failed` for 404, 409 and 412. |
| `groot inspect [--json]` | Read explicit providers and ports from source without invoking constructors. |
| `groot inspect --full --json` | [IR 2.0](docs/ir-v2.md) adds bindings, typed configuration, endpoints and authored semantic facts. |
| `groot inspect service shipping/quote --live --json` | Inspect the latest minute of operation counts and latency from a reporting development host. |
| `groot plan`, `groot apply --expect ID` | [Preview and apply](docs/planning.md) the additive changes from the optional `plan` in `groot.yaml`. |
| `groot project migrate --dry-run` | Preview combining older project files. Omit `--dry-run` to apply the migration. |
| `groot clean` | Remove disposable files under `.groot/tmp/`. Use `--dry-run` to preview. |
| `groot config list\|schema\|sync\|validate\|explain\|diff` | Manage [typed configuration](docs/configuration.md) and trace values to their sources. |
| `groot test` | Run the native test suite. Add `--all-providers` to repeat it with each provider combination. |
| `groot routes`, `groot openapi`, `groot mcp tools` | Review routes and native protocol contracts. |
| `groot contracts export`, `groot contracts check` | Save and verify `api/openapi.json` and `api/mcp.json`. |
| `groot access heimdall --json` | Map HTTP, MCP and custom routes and their dependencies to [Heimdall permissions](docs/heimdall.md) or an explicit `@public`. |
| `groot access heimdall --check FILE [--manifest FILE] [--json]` | Check operation coverage and optionally compare permission names with the Heimdall product manifest. |
| `groot run --transport mcp --mcp-mode stdio` | Start a local MCP process with no HTTP listener. |
| `groot migrate plan` | Review a [PostgreSQL migration](docs/migrations.md) before applying it. |
| `groot graph`, `groot impact ID`, `groot context ID` | [Inspect dependencies](docs/queries.md), follow reverse references, and select nearby facts. |
| `groot diff --base FILE --fail-on breaking` | Compare the service with an IR snapshot. Use [`--base main`](docs/queries.md) to compare with the committed service. |
| `groot workspace check`, `groot storage check` | Validate workspace links and declared storage contracts. |
| `groot workspace impact SERVICE/ID` | Follow a change to a type, event or operation across service boundaries. |
| `groot wire` | Refresh Go Wire or generated TypeScript composition and settings. |
| `groot explain GRT101` | Show the meaning and remediation for an architecture diagnostic. |
| `groot check --json` | Check architecture, declarations, wiring and native types. A clean result prints `[]`. Omit the flag for text diagnostics. |
| `groot dev` | Watch source, verify a candidate and switch only after it passes the dependency readiness check. The development proxy is loopback only. |
| `groot run` | Build and serve only when existing wiring passes checks. |
| `groot build` | Create `dist/app`, `dist/contracts` and `dist/groot`. Run from `dist/app` with `./service` or `node index.js`. Select adapters by configuration at startup. |
| `groot build --provider invoices/catalog=memory` | [Fix one or more adapters](docs/providers.md#fix-a-provider-at-build-time) for a deployment. Repeat the flag for different families. |
| `groot version`, `groot doctor` | Review backend versions, verify compatibility and detect stale or edited artifacts. |
| `groot upgrade [--check] [--json]` | Update this CLI to the latest stable version. Use `--check` to preview the change. |
| `groot runtime update --dry-run --json` | Preview changes to a pinned runtime. Apply the reviewed plan with `groot runtime update --expect ID`. |

Use `GROOT_ADDR` to change the default listener at `127.0.0.1:8080`. For Go, set `GROOT_NAME` for the service title. Set `GROOT_ENV=production` to disable `/docs` and `/openapi.json`. Check `/healthz` for liveness and `/readyz` for dependency readiness. Set `GROOT_MCP_STDIO=true` to use MCP over standard input and output without an HTTP listener. Send logs to stderr.

For Go, run `groot check` and `go test ./...` in CI. Direct Go build and run commands bypass the CLI checks. The checker evaluates active production imports. Run checks separately for other build configurations. See the [acceptance checklist](docs/implementation.md) for the reproducible tests and their limits.

## Read and publish the design

Browse the [live documentation](https://groot.techsavvyash.dev/documentation), [local feature directory](docs/documentation.md) or [design overview](docs/design.md). To preview the homepage and Quartz with Node.js 22+, npm 10.9.2+, Bash, curl and tar, run the following from the repository root.

```sh
./site/build.sh --serve
```

Visit [the local site](http://127.0.0.1:4317). Set `PORT=4318` to use another port. To rebuild and publish to production with an authenticated Vercel account, run both commands in order.

```sh
./site/build.sh
./site/deploy.sh techsavvyashs-projects
```

The build serves `site/homepage/` at `/`, the Quartz guide at `/documentation`, the design overview at `/design` and versioned schemas and fixtures at `/spec/`. The deploy script stages only the rendered files from `.quartz/public`. The local transcript in `reference/` stays out of Git and the site.

## Architecture references

- [Books Preview](docs/books-preview.md) shows typed controllers, an independent handler, MCP composition and a shared store in both languages.
- [Architecture and reliability](docs/architecture.md) covers domain boundaries, application contracts and durable services.
- [Developer experience](docs/framework.md) covers conventions and proposed extensions.
- [Wire investigation](docs/wire-experience.md) and [dependency wiring](docs/wiring.md) explain constructor sharing and build-time checks.
- [Huma investigation](docs/huma-experience.md) and [MCP investigation](docs/mcp-experience.md) compare transports and show the generated contracts.
- [Contracts and errors](docs/contracts.md) covers exported schemas, safe errors, operation spans and metrics.
