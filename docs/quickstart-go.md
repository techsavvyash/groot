---
title: "Go quickstart"
---

# Build a Go service

Turn an empty directory into a shipping service. First send a parcel's destination to an HTTP endpoint. Then set the price in one Go method and expose the same quote to an MCP client.

You need Go 1.25+ and curl. You can also [build this in Effect TypeScript](quickstart-typescript.md). Neither tutorial requires a database.

## Install the CLI

If `groot version` already works, [create the project](#create-the-project). Otherwise install the latest release.

```sh
go install github.com/techsavvyash/groot/cmd/groot@latest
groot version
```

If your shell cannot find `groot`, [add Go's binary directory to your PATH](quickstart.md#using-go).

## Create the project

Open a terminal in the directory where you keep your projects. Start outside the Groot repository.

```sh
groot new shipping-go --lang go
cd shipping-go
```

Groot creates a Go module and pins its runtime in the project. Open `groot.yaml` to see which transports are enabled. A transport can start without any business operations.

## Add a quote

```sh
groot generate service shipping/quote
groot generate http shipping/quote
groot generate mcp shipping/quote
groot wire
groot routes
```

The first command adds the `Quote` service, its test and an interface in `ports/inbound`. The next two generate callers for that interface. Wire assembles the dependency graph. The route list should include this line.

```text
POST "/v1/shipping/quote" route:shipping/quote
```

## Make the first request

Keep this terminal open.

```sh
groot dev
```

When the server is ready, run this in **a second terminal**.

```sh
curl -fsS http://127.0.0.1:8080/v1/shipping/quote \
  -H 'Content-Type: application/json' \
  -d '{"value":"local"}'
```

```json
{"result":"local"}
```

The generated service echoes its input. You have already exercised the HTTP adapter, the inbound port and the service.

## Set a price

Charge USD 5 for local deliveries and USD 12 for every other destination. Replace **`internal/shipping/app/quote.go`** with this file.

```go
package app

import "context"

type Quote struct{}

func NewQuote() *Quote { return &Quote{} }

func (*Quote) Execute(ctx context.Context, value string) (string, error) {
	if value == "local" {
		return "USD 5.00", ctx.Err()
	}
	return "USD 12.00", ctx.Err()
}
```

Save the file. Wait for `groot dev` to serve the new revision, then repeat the request. The same URL now returns a price.

```json
{"result":"USD 5.00"}
```

Change `local` to `regional` in the request to get `USD 12.00`. The [MCP tool](mcp.md#call-a-tool) named `shipping_quote` calls that same method. Neither adapter needs a price calculation.

## Test both destinations

The generated test still expects an echo. Replace **`internal/shipping/app/quote_test.go`** with this unit test.

```go
package app

import (
	"context"
	"testing"
)

func TestQuote(t *testing.T) {
	service := NewQuote()
	cases := map[string]string{"local": "USD 5.00", "regional": "USD 12.00"}
	for zone, want := range cases {
		got, err := service.Execute(context.Background(), zone)
		if err != nil || got != want {
			t.Errorf("%s: got %q, %v; want %q", zone, got, err, want)
		}
	}
}
```

Stop the server with **Ctrl+C** in the first terminal. From `shipping-go/` run the package test, then check and package the whole project.

```sh
go test ./internal/shipping/app
groot test
groot build
```

Look for `dist/app/service`. Keep the other files in `dist/app/` alongside it when you [deploy](build.md).

## Explore the project

- [Domain rules](domain.md) moves the price into a pure function and demonstrates an architecture check.
- [Project structure](project-layout.md) maps the files you just generated.
- [HTTP routes](http.md) gives the quote a second URL without copying its implementation.
- [MCP tools](mcp.md) walks through a real tool call.
- [Storage adapters](adapters.md) adds an outbound port when your rates need to come from a store.
