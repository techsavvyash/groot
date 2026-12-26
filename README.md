# Groot

Build Go and Effect TypeScript microservices with one CLI. Generate a service, expose it over HTTP and MCP, and inspect the provider graph in a shared format.

**[Quickstart](docs/quickstart.md)** · [Live documentation](https://groot-docs.vercel.app/quickstart) · [Generate and ship](docs/generation.md) · [Public IR 2.0](docs/ir-v2.md)

## Install Groot

With Git, Go 1.25+, Node.js 22.19+ and npm on Unix, run the installer from a clone. Choose a Git revision you trust.

```sh
git clone https://github.com/techsavvyash/groot.git
./groot/scripts/install.sh --prefix "$HOME/.local" --revision HEAD
export PATH="$HOME/.local/bin:$PATH"
groot version --json
```

The installed CLI and language tools move together under the prefix. The source checkout can be removed after installation.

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

Both backends use [Groot IR 1.0](docs/ir-v1.md) for explicit provider exports. [IR 2.0](docs/ir-v2.md) describes the application graph, contracts, configuration and authored evidence. See the [JSON Schema](spec/ir/v1/application.schema.json) and [conformance suite](tests/conformance/README.md).

## Develop Groot

From the repository root, use Go 1.25 or later. The workspace includes the CLI and the separate runtime module. Test both explicitly.

```sh
go test ./... ./runtimes/go/...
go vet ./... ./runtimes/go/...
go build -o ./groot ./cmd/groot
export PATH="$PWD:$PATH"
```

For TypeScript development, use Node.js 22.19 or later and npm from the repository root.

```sh
npm ci
npm run typecheck
npm test
npm run build
```

With Python 3.9+ and `jsonschema>=4.18,<5`, verify both backends and run the live transport tests on Unix.

```sh
python3 tests/conformance/check.py
python3 tests/config/check.py
GROOT_ACCEPTANCE=1 go test -count=1 -timeout 25m ./tests/acceptance
```

Run `./scripts/verify.sh --clean` for the full checkout test on Unix. Use `./scripts/verify.sh --published` to repeat it against the same revision cloned from GitHub in a temporary directory. For database tests, put PostgreSQL server tools on PATH or set `GROOT_PG_BINDIR`. Set `GROOT_VERIFY_POSTGRES=1` to require those tools. The [storage tests](tests/storage/README.md) start disposable, private clusters.

## Create a service

Follow the [quickstart](docs/quickstart.md) for prerequisites and a complete HTTP and MCP example. Run outside the Groot workspace. Substitute `--lang go` for a Go application.

```sh
groot new shipping --lang typescript
cd shipping
groot generate service shipping/quote
groot generate http shipping/quote
groot generate mcp shipping/quote
groot inspect --json
groot dev
```

Commit the generated `.groot/runtime` directory and dependency locks. On a fresh TypeScript checkout, run `npm ci`. For framework development you can opt in to using a local checkout with `--framework /path/to/groot` or `GROOT_FRAMEWORK`.

## Commands and checks

Run commands from the service directory containing `go.mod` or the generated `package.json`.

| Command | Behavior |
| --- | --- |
| `groot generate module shipping --layout compact` | Create a module. Use `groot refactor module shipping --layout split` as it grows. |
| `groot generate port outbound shipping/rates` | Create a service-owned storage port. |
| `groot generate adapter outbound shipping/memory --implements Rates` | Add an adapter for that port. |
| `groot generate service feature/name` | Create an inbound port, service and provider declaration. |
| `groot generate http feature/name` or `groot generate mcp feature/name` | Add a transport for a previously generated service. |
| `groot inspect [--json]` | Read explicit providers and ports from source without invoking constructors. |
| `groot inspect --full --json` | [IR 2.0](docs/ir-v2.md) adds bindings, typed configuration, endpoints and authored semantic facts. |
| `groot inspect service shipping/quote --live --json` | Inspect the latest minute of operation counts and latency from a reporting development host. |
| `groot plan`, `groot apply --expect ID` | [Preview and apply](docs/planning.md) the additive changes from `application.yaml`. |
| `groot config list\|schema\|sync\|validate\|explain\|diff` | Manage [typed configuration](docs/configuration.md) and trace values to their sources. |
| `groot test` | Run the native test suite. Add `--all-providers` to repeat it with each provider combination. |
| `groot routes`, `groot openapi`, `groot mcp tools` | Review routes and native protocol contracts. |
| `groot contracts export`, `groot contracts check` | Save and verify `api/openapi.json` and `api/mcp.json`. |
| `groot graph`, `groot impact ID`, `groot context ID` | [Inspect dependencies](docs/queries.md), follow reverse references, and select nearby facts. |
| `groot diff --base FILE --fail-on breaking` | Compare the current service with a full snapshot or committed Git snapshot. |
| `groot workspace check`, `groot storage check` | Validate workspace links and declared storage contracts. |
| `groot wire` | Refresh Go Wire or generated TypeScript composition and settings. |
| `groot explain GRT101` | Show the meaning and remediation for an architecture diagnostic. |
| `groot check --json` | Check architecture, declarations, wiring and native types. A clean result prints `[]`. Omit the flag for text diagnostics. |
| `groot dev` | Watch source, verify a candidate and switch only after it passes a health check. The development proxy is loopback only. |
| `groot run` | Build and serve only when existing wiring passes checks. |
| `groot build` | Create `dist/app`, `dist/contracts` and `dist/groot`. Run from `dist/app` with `./service` or `node index.js`. |
| `groot version`, `groot doctor` | Review backend versions, verify compatibility and detect stale or edited artifacts. |
| `groot runtime update --dry-run --json` | Preview changes to a pinned runtime. Apply the reviewed plan with `groot runtime update --expect ID`. |

Use `GROOT_ADDR` to change the default listener at `127.0.0.1:8080`. For Go, set `GROOT_NAME` for the service title. Set `GROOT_ENV=production` to disable `/docs` and `/openapi.json`. The runtime also serves `/healthz`. Set `GROOT_MCP_STDIO=true` to use MCP over standard input and output without an HTTP listener. Send logs to stderr.

For Go, run `groot check` and `go test ./...` in CI. Direct Go build and run commands bypass the CLI checks. The checker evaluates active production imports. Run checks separately for other build configurations. See the [acceptance checklist](docs/implementation.md) for tested guarantees and outstanding work.

## Read and publish the design

Open the [live site](https://groot-docs.vercel.app) or [local design overview](docs/index.md). To preview Quartz with Node.js 22+, npm 10.9.2+, Bash, curl and tar, run the following from the repository root.

```sh
./site/build.sh --serve
```

Visit [the local site](http://127.0.0.1:4317). Set `PORT=4318` to use another port. To rebuild and publish to production with an authenticated Vercel account, run both commands in order.

```sh
./site/build.sh
./site/deploy.sh techsavvyashs-projects
```

Quartz reads only `docs/`. The deploy script stages the rendered files in `.quartz/public` separately. The local transcript in `reference/` stays out of Git and the site.

## Architecture references

- [Books Preview](docs/books-preview.md) shows grouped handlers, a standalone registration function and an MCP tool.
- [Architecture and reliability](docs/architecture.md) covers domain boundaries, application contracts and durable services.
- [Developer experience](docs/framework.md) covers conventions and proposed extensions.
- [Wire investigation](docs/wire-experience.md) and [dependency wiring](docs/wiring.md) explain constructor sharing and build-time checks.
- [Huma investigation](docs/huma-experience.md) and [MCP investigation](docs/mcp-experience.md) compare transports and show the generated contracts.
- [Framework contracts](docs/contracts.md) describes the proposed checks, observability and storage roadmap.
