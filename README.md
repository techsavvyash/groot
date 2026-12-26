# Groot

Groot is a microservice framework with a Go CLI. The current CLI generates Go services. Write a business capability once and expose it through HTTP and MCP. Groot scaffolds the Go packages, assembles one dependency graph with Wire and checks architectural boundaries before startup.

**Early implementation.** The [Quartz design](https://groot-docs.vercel.app) describes a broader roadmap. This README covers the working subset in this checkout.

## Repository layout

| Directory | Responsibility |
| --- | --- |
| `cmd/groot`, `internal/cli` | Go executable, commands and diagnostic output |
| `backends/go` | Architecture checks, code generation, Wire and native builds |
| `runtimes/go` | Standalone Go module for HTTP, MCP, configuration and error handling |
| `backends/typescript` | Effect and TypeScript Compiler API workspace |
| `runtimes/typescript` | Independent Effect runtime workspace |

Both backends use [Groot IR 1.0](docs/ir-v1.md) for explicit provider exports. See the [JSON Schema](spec/ir/v1/application.schema.json) and [conformance suite](tests/conformance/README.md). The Go CLI generates services today. TypeScript scaffolding is in development.

## Develop Groot

From the repository root, use Go 1.25 or later. The workspace includes the CLI and the separate runtime module. Test both explicitly.

```sh
go test ./... ./runtimes/go/...
go vet ./... ./runtimes/go/...
go build -o ./groot ./cmd/groot
export PATH="$PWD:$PATH"
```

For TypeScript development, use Node.js 22.18 or later and npm from the repository root.

```sh
npm ci
npm run typecheck
npm test
npm run build
```

## Create a service

Run these commands outside the Groot workspace, with the CLI on your PATH.

```sh
groot new --module example.com/shipping shipping
cd shipping
groot generate service shipping/quote
groot generate http shipping/quote
groot generate mcp shipping/quote
groot inspect --json
groot dev
```

In another terminal, try the generated endpoint.

```sh
curl -sS http://127.0.0.1:8080/v1/shipping/quote \
  -H 'Content-Type: application/json' -d '{"value":"parcel"}'
```

Both the HTTP operation and the `shipping_quote` MCP tool echo the value. Replace this behavior in `internal/shipping/app/quote.go` and update its test. The two inbound adapters own their request and response types.

The starter uses a local Go `replace` directive pointing to `runtimes/go` in this checkout. Pass `--framework /absolute/path/to/groot` before the project name if the CLI cannot locate the source. Collaborators need a local checkout and a matching replacement path until Groot has a published release.

## Commands and checks

Run commands from the service directory containing `cmd/service/main.go`.

| Command | Behavior |
| --- | --- |
| `groot generate service feature/name` | Create an inbound port, service, test and Wire provider set. |
| `groot generate http feature/name` or `groot generate mcp feature/name` | Add a transport for a previously generated service. |
| `groot inspect [--json]` | Read explicit providers and ports from source without invoking constructors. |
| `groot wire` | Refresh generated injector inputs and run the pinned Wire generator. Handwritten injectors such as Books are preserved. |
| `groot check --json` | Report architecture violations or stale wiring as JSON. A clean result prints `[]`. Omit the flag for text diagnostics. |
| `groot dev` | Refresh wiring, build and serve once. Restart after edits. |
| `groot run` | Build and serve only when existing wiring passes checks. |
| `groot build` | Check existing wiring and write the executable to `./service`. |

Use `GROOT_ADDR` to change the default listener at `127.0.0.1:8080`. Set `GROOT_NAME` for the service title. Set `GROOT_ENV=production` to disable `/docs` and `/openapi.json`. The runtime also serves `/healthz`. Set `GROOT_MCP_STDIO=true` to use MCP over standard input and output without an HTTP listener. Send logs to stderr.

Run `groot check` and `go test ./...` in CI. Direct Go build and run commands bypass the CLI checks. The checker evaluates active production imports. Run checks separately for other build configurations. Hot reload, standalone contract export and drift checks, comprehensive duplicate registration detection, OpenTelemetry metrics, and durable storage generators remain future work.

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
