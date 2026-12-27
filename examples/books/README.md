# Books Preview

[Go](go) and [Effect TypeScript](typescript) implement the same read-only invoice and payment-plan preview. Both start with an in-memory catalog and can select PostgreSQL. Both expose HTTP, MCP over HTTP and MCP over stdio.

## Compare fresh projects automatically

After [installing Groot](../../docs/quickstart.md), run this command at the repository root with Python 3.9+, Go and Node.js installed.

```sh
python3 tests/books/parity.py --cli "$(command -v groot)"
```

It creates temporary services, builds them, compares their public results over loopback and shuts them down. To keep a pair of projects, follow the steps below.

## Scaffold two independent projects

With the [Groot CLI installed](../../docs/quickstart.md), run these commands in a fresh directory.

```sh
groot new books-go --lang go --template books
groot new books-ts --lang typescript --template books
```

Open a terminal in each project. Run `groot dev` inside `books-go` and `GROOT_ADDR=127.0.0.1:8081 groot dev` inside `books-ts`. Once both are ready, run the comparison from the Groot repository root with Node.js 22.19 or later.

```sh
node examples/books/compare.mjs
```

The client compares the two previews, catalog entries and MCP instalments. It exits with a nonzero status on a mismatch. Pass two local port numbers to use different ports. The [walkthrough](../../docs/books-preview.md) includes the requests, an edit to the pricing rule, provider selection and an extension using each generator.

## Work on the templates

The [application declaration](application.yaml) supplies both targets. [template.json](template.json) lists the reviewed source files packaged into the toolkit. The checked-in projects use checkout-relative runtime paths. Generated projects carry portable runtime copies and a resolved declaration.

From the repository root, `npm ci && npm run build` builds the TypeScript packages. Install example dependencies with `(cd examples/books/typescript && npm ci)`. Run Groot commands inside the chosen project. To test both without changing either project, run `python3 tests/books/parity.py --projects examples/books --cli "$(command -v groot)"` with the matching installed revision. Add `--postgres` to exercise a disposable local cluster.

## Original hand-wired Go example

The existing [Go service](cmd/service) demonstrates Wire and native registrations directly. It uses the same pricing scenario and an in-memory catalog.

From the repository root, run the service with Go 1.25 or later.

```sh
go run ./examples/books/cmd/service
```

In a second terminal, try both HTTP operations.

```sh
curl -sS http://127.0.0.1:8080/v1/invoices/preview \
  -H 'Content-Type: application/json' \
  -d '{"quantity":12,"unit_price_paise":10000}'
curl -sS http://127.0.0.1:8080/v1/payment-plans
```

The subtotal is 120000 paise. Buying at least ten units earns a 5% discount, bringing the total to 114000 paise. The available payment counts are 1 and 3. Explore [the API](http://127.0.0.1:8080/docs) or inspect [the generated OpenAPI](http://127.0.0.1:8080/openapi.json) in development.

Connect an MCP client over Streamable HTTP to `http://127.0.0.1:8080/mcp`. Call `preview_payment_plan` with the following arguments.

```json
{"units":12,"price_paise":10000,"payments":3}
```

The tool returns three instalments of 38000 paise each. Requesting two payments returns a tool error with the code `invoices.plan_unavailable`.

### Follow the original dependencies

[Wire](cmd/service/wire.go) uses [the invoice providers](internal/invoices/providers.go) to construct one preview service and one plans service. [Registration](cmd/service/register.go) gives both adapters the same application services. Change the [pricing rule](internal/invoices/domain/price.go) to affect both transports. Replace the memory provider and its binding to supply another [plan store](internal/invoices/ports/outbound/plans.go).

Regenerate the injector after changing the graph. The integration test runs a local server and uses the official Go MCP client.

```sh
go generate ./examples/books/cmd/service
go test ./examples/books/...
```
