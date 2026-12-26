# Books Preview

This service previews an invoice and splits its discounted total into instalments. All amounts are integer INR paise. The plans live in memory. A preview never creates an invoice.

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

## Follow the dependencies

[Wire](cmd/service/wire.go) uses [the invoice providers](internal/invoices/providers.go) to construct one preview service and one plans service. [Registration](cmd/service/register.go) gives both adapters the same application services. Change the [pricing rule](internal/invoices/domain/price.go) to affect both transports. Replace the memory provider and its binding to supply another [plan store](internal/invoices/ports/outbound/plans.go).

Regenerate the injector after changing the graph. The integration test runs a local server and uses the official Go MCP client.

```sh
go generate ./examples/books/cmd/service
go test ./examples/books/...
```
