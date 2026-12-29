# Books examples

Choose one project. Each implements the same read-only invoice preview and payment plans over HTTP and MCP. Both start with an in-memory catalog.

| Project | Pricing rule | API snapshots |
| --- | --- | --- |
| [books-go](books-go/) · Go | [price.go](books-go/internal/invoices/domain/price.go) | [OpenAPI](books-go/api/openapi.json) · [MCP](books-go/api/mcp.json) |
| [books-ts](books-ts/) · Effect TypeScript | [price.ts](books-ts/src/modules/invoices/domain/price.ts) | [OpenAPI](books-ts/api/openapi.json) · [MCP](books-ts/api/mcp.json) |

## Run from this checkout

[Install Groot](../docs/quickstart.md) and start at the repository root. Each project uses the local runtime for its language. Run `groot plan`, `groot test` or `groot build` inside the project you choose.

### books-go

```sh
cd examples/books-go
go mod download
groot dev
```

### books-ts

Build the TypeScript packages once from the repository root. Use a second terminal if Go is already running.

```sh
npm ci
npm run build
cd examples/books-ts
npm ci
GROOT_ADDR=127.0.0.1:8081 groot dev
```

## Compare the running projects

From the repository root, run the [comparison client](compare.mjs) with Node.js 22.19 or newer.

```sh
node examples/compare.mjs
```

Both services should quote ₹1,140 for twelve items at ₹100 each. The MCP tool splits that total into three instalments of ₹380. To change ports, pass the Go port first and the TypeScript port second.

To test both projects without starting them yourself, run `python3 tests/books/parity.py --projects examples --cli "$(command -v groot)"` from the repository root. Add `--postgres` with PostgreSQL server tools on your path to test each project's migration in a separate disposable database.

## Scaffold a portable project

Run either command outside the checkout. Groot bundles the runtime and writes the project declaration.

```sh
groot new books-go --lang go --template books
groot new books-ts --lang typescript --template books
```

The [walkthrough](../docs/books-preview.md) covers requests, pricing changes, new operations and PostgreSQL. Each project has its own declaration in [books-go/application.yaml](books-go/application.yaml) or [books-ts/application.yaml](books-ts/application.yaml). The [template manifest](books.template.json) lists which files Groot copies from each project.
