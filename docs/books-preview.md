---
title: "D · Books design example"
---

# Books Preview from end to end

> For current decisions on declarations and shared instances, see [Modules and providers](providers.md). This chapter preserves the earlier design and examples.

A complete application design for the proposed Groot API. The Go listings show the application author's files. Groot packages and generated startup code are hypothetical. The example uses a read-only memory store for plan settings and is local and unauthenticated. It never issues an invoice or writes customer data.

**User story.** A seller wants to preview a bulk discount. The web app displays totals and available payment plans separately. An assistant should answer “What would 12 notebooks at ₹100 each cost, split into three payments?” with one tool call.

| Interaction | Dependencies | Form |
| --- | --- | --- |
| POST /v1/invoices/preview | Preview | Method on an HTTP handler |
| GET /v1/payment-plans | Plans | Standalone registration function |
| MCP preview_payment_plan | Preview and Plans | Method on an MCP handler |

Example policies only. Buy 10 or more units of the same item to receive 5% off. Round the discount down to a whole paise. Offer one or three payments. Put any remainder in the first payment. Reject plans with zero-value payments.

See the [route, error and architecture checks](contracts.md) and [generated Huma OpenAPI output](books.huma.openapi.json).

## Try the design from the outside

Proposed commands for a developer after creating the files below.

```sh
groot dev
```

From another terminal, preview a sale.

```sh
curl -s http://127.0.0.1:8080/v1/invoices/preview \
  -H 'Content-Type: application/json' \
  -d '{"quantity":12,"unit_price_paise":10000}'
```

```json
{"subtotal_paise":120000,"discount_paise":6000,"total_paise":114000}
```

GET /v1/payment-plans returns `{"counts":[1,3]}`. An MCP client connected to /mcp calls the following tool after initialization.

```json
{
  "name": "preview_payment_plan",
  "arguments": {"units":12,"price_paise":10000,"payments":3}
}
```

The structured result contains the same total and the requested breakdown.

```json
{"total_paise":114000,"instalments_paise":[38000,38000,38000]}
```

## Project layout

```text
books/
├── go.mod                            example.com/books
├── cmd/service/
│   ├── main.go                       scaffolded
│   ├── wire_gen.go                   generated injector
│   └── startup_gen.go                generated host registration
├── internal/bootstrap/app.go        application declaration
└── internal/invoices/
    ├── module.go                     handlers and error catalog
    ├── providers.go                  native Wire set (generation only)
    ├── errors.go                     catalog mapping
    ├── ports/inbound/invoices.go      use cases called by HTTP and MCP
    ├── ports/outbound/plans.go        storage contract
    ├── domain/
    │   ├── price.go
    │   └── price_test.go
    ├── app/
    │   ├── preview.go
    │   ├── plans.go
    │   └── plans_test.go
    └── adapters/
        ├── inbound/
        │   ├── httpapi/
        │   │   ├── routes.go
        │   │   ├── preview.go
        │   │   └── plans.go
        │   └── mcp/
        │       ├── tools.go
        │       └── preview_plan.go
        └── outbound/
            └── memory/
                └── plans.go
```

The scaffold supplies go.mod with the chosen Groot version. See [the wiring walkthrough](wiring.md) for the application declaration and generated buildApp function. All examples below use the same proposed API.

## 1. Start the application

**cmd/service/main.go**

```go
package main

import (
	"log"

	"github.com/techsavvyash/groot"
)

func main() {
	if err := groot.Run(buildApp); err != nil {
		log.Fatal(err)
	}
}
```

Groot supplies buildApp in startup_gen.go. The development command regenerates it from declared modules. Run owns configuration, startup, signal handling and graceful shutdown. Adding a handler leaves main.go untouched.

**internal/invoices/providers.go**

```go
//go:build wireinject

package invoices

import (
	"example.com/books/internal/invoices/adapters/outbound/memory"
	"example.com/books/internal/invoices/app"
	"example.com/books/internal/invoices/ports/inbound"
	"example.com/books/internal/invoices/ports/outbound"
	"github.com/goforj/wire"
)

var Providers = wire.NewSet(
	memory.NewPlans,
	wire.Bind(new(outbound.PlanStore), new(*memory.Plans)),
	app.NewPreview,
	wire.Bind(new(inbound.Previewer), new(*app.Preview)),
	app.NewPlans,
	wire.Bind(new(inbound.PlanLister), new(*app.Plans)),
	wire.Bind(new(inbound.PlanSplitter), new(*app.Plans)),
)
```

The CLI inserts new service constructors here. The wireinject build tag keeps Wire out of normal builds. The application package can be loaded without this file.

**internal/invoices/module.go**

```go
package invoices

import (
	"example.com/books/internal/invoices/adapters/inbound/httpapi"
	mcptools "example.com/books/internal/invoices/adapters/inbound/mcp"
	"github.com/techsavvyash/groot"
)

var Module = groot.Module{
	Name:   "invoices",
	Errors: Catalog,
	Handlers: groot.Handlers(
		httpapi.NewHandler,
		httpapi.RegisterPlans,
		mcptools.NewHandler,
	),
}
```

There are two supported registration shapes. A constructor returns a handler with a Register method, or a standalone registration function takes the transport host and its dependencies directly. The generator distinguishes them by signature. Both ultimately call the same typed transport helpers. Constructors and registration functions run once per application instance.

**internal/invoices/errors.go**

```go
package invoices

import (
	"example.com/books/internal/invoices/domain"
	"example.com/books/internal/invoices/ports/inbound"
	"github.com/techsavvyash/groot/fault"
)

var Catalog = fault.Catalog{
	fault.Define(domain.ErrInvalidLine, "invoices.invalid_line", fault.Invalid, "Invalid quantity or unit price"),
	fault.Define(inbound.ErrPlan, "invoices.plan_unavailable", fault.Invalid, "Payment plan unavailable"),
	fault.Define(inbound.ErrStore, "invoices.plan_store_unavailable", fault.Unavailable, "Payment plans temporarily unavailable"),
}
```

The domain and inbound contract own ordinary Go errors. This module-owned catalog attaches stable codes and safe public text. Transports propagate errors to Groot for classification, telemetry and presentation.

## 2. Calculate an invoice

**internal/invoices/domain/price.go**

```go
package domain

import "errors"

var ErrInvalidLine = errors.New("invalid quantity or price")

type Totals struct {
	Subtotal int64
	Discount int64
	Total    int64
}

func Price(quantity, unitPaise int64) (Totals, error) {
	if quantity < 1 || quantity > 100_000 ||
		unitPaise < 1 || unitPaise > 1_000_000_000 {
		return Totals{}, ErrInvalidLine
	}
	subtotal := quantity * unitPaise
	var discount int64
	if quantity >= 10 {
		discount = subtotal / 20
	}
	return Totals{
		Subtotal: subtotal,
		Discount: discount,
		Total:    subtotal - discount,
	}, nil
}
```

The input bounds are illustrative business limits that also keep multiplication within int64. Every amount is in INR paise. The domain has no transport dependencies.

**internal/invoices/app/preview.go**

```go
package app

import "example.com/books/internal/invoices/domain"

type Preview struct{}

func NewPreview() *Preview { return &Preview{} }

func (*Preview) Calculate(quantity, unitPaise int64) (domain.Totals, error) {
	return domain.Price(quantity, unitPaise)
}
```

Preview is deliberately thin here. It gives both clients a single entry point if product lookup or actor-specific limits arrive later. A framework should also allow a simple function when that extra layer has no value.

### Define the inbound ports

**internal/invoices/ports/inbound/invoices.go**

```go
package inbound

import (
	"context"
	"errors"

	"example.com/books/internal/invoices/domain"
)

var (
	ErrPlan  = errors.New("payment plan unavailable")
	ErrStore = errors.New("payment plan store unavailable")
)

type Previewer interface {
	Calculate(quantity, unitPaise int64) (domain.Totals, error)
}

type PlanLister interface {
	Counts(context.Context) ([]int64, error)
}

type PlanSplitter interface {
	Split(ctx context.Context, total, count int64) ([]int64, error)
}
```

The HTTP preview and MCP tool both call Previewer. Only the HTTP plans endpoint needs PlanLister. Only the MCP tool needs PlanSplitter. The same app.Plans instance implements both planning ports. HTTP and MCP are inbound adapters. Their framework registration methods are outside these contracts.

### Load available plans through an outbound port

**internal/invoices/ports/outbound/plans.go**

```go
package outbound

import "context"

// Counts returns a fresh sorted snapshot of distinct positive payment counts.
// An empty slice disables all plans. A failed read must return an error.
type PlanStore interface {
	Counts(context.Context) ([]int64, error)
}
```

**internal/invoices/adapters/outbound/memory/plans.go**

```go
package memory

import "context"

type Plans struct{ counts []int64 }

func NewPlans() *Plans { return &Plans{counts: []int64{1, 3}} }

func (p *Plans) Counts(ctx context.Context) ([]int64, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	return append([]int64{}, p.counts...), nil
}
```

The same port can be backed by PostgreSQL, DynamoDB or MongoDB. The [storage design](contracts.md#storage-providers) specifies binding and conformance tests.

**internal/invoices/app/plans.go**

```go
package app

import (
	"context"
	"example.com/books/internal/invoices/ports/inbound"
	"fmt"
	"slices"

	"example.com/books/internal/invoices/ports/outbound"
)

type Plans struct{ store outbound.PlanStore }

func NewPlans(store outbound.PlanStore) *Plans { return &Plans{store: store} }

func (p *Plans) Counts(ctx context.Context) ([]int64, error) {
	counts, err := p.store.Counts(ctx)
	if err != nil {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		return nil, fmt.Errorf("%w: %w", inbound.ErrStore, err)
	}
	return counts, nil
}

func (p *Plans) Split(ctx context.Context, total, count int64) ([]int64, error) {
	counts, err := p.Counts(ctx)
	if err != nil {
		return nil, err
	}
	if !slices.Contains(counts, count) || total < count {
		return nil, inbound.ErrPlan
	}
	amounts := make([]int64, count)
	for i := range amounts {
		amounts[i] = total / count
	}
	amounts[0] += total % count
	return amounts, nil
}
```

## 3. Expose HTTP

The [Huma experiment](huma-experience.md) uses native Huma registration with the standard library mux. The application ports remain unchanged. These files show the recommended Groot surface, including a proposed catalog helper named httpx.Public. The isolated tests used a local error mapper in its place.

**internal/invoices/adapters/inbound/httpapi/routes.go**

```go
package httpapi

import (
	"net/http"

	"example.com/books/internal/invoices/ports/inbound"
	"github.com/danielgtaylor/huma/v2"
)

type Handler struct{ preview inbound.Previewer }

func NewHandler(preview inbound.Previewer) *Handler {
	return &Handler{preview: preview}
}

func (h *Handler) Register(api huma.API) {
	huma.Register(api, huma.Operation{
		OperationID: "previewInvoice",
		Method:      http.MethodPost,
		Path:        "/v1/invoices/preview",
		Summary:     "Preview an invoice in INR paise",
		Tags:        []string{"Invoices"},
		Errors:      []int{400, 413, 415},
	}, h.Preview)
}

func RegisterPlans(api huma.API, plans inbound.PlanLister) {
	huma.Register(api, huma.Operation{
		OperationID: "listPaymentPlans",
		Method:      http.MethodGet,
		Path:        "/v1/payment-plans",
		Summary:     "List available payment counts",
		Tags:        []string{"Invoices"},
		Errors:      []int{503},
	}, listPlans(plans))
}
```

**internal/invoices/adapters/inbound/httpapi/preview.go**

```go
package httpapi

import (
	"context"

	"example.com/books/internal/invoices/domain"
	"github.com/techsavvyash/groot/httpx"
)

type PreviewInput struct{ Body PreviewRequest }

type PreviewRequest struct {
	Quantity int64 `json:"quantity" minimum:"1" maximum:"100000" example:"12" doc:"Number of units"`
	Unit     int64 `json:"unit_price_paise" minimum:"1" maximum:"1000000000" example:"10000" doc:"Price per unit in INR paise"`
}

type PreviewOutput struct{ Body PreviewResponse }

type PreviewResponse struct {
	Subtotal int64 `json:"subtotal_paise"`
	Discount int64 `json:"discount_paise"`
	Total    int64 `json:"total_paise"`
}

func (h *Handler) Preview(ctx context.Context, in *PreviewInput) (*PreviewOutput, error) {
	t, err := h.preview.Calculate(in.Body.Quantity, in.Body.Unit)
	if err != nil {
		return nil, httpx.Public(ctx, err, domain.ErrInvalidLine)
	}
	return &PreviewOutput{Body: PreviewResponse{
		Subtotal: t.Subtotal,
		Discount: t.Discount,
		Total:    t.Total,
	}}, nil
}
```

**internal/invoices/adapters/inbound/httpapi/plans.go**

```go
package httpapi

import (
	"context"

	"example.com/books/internal/invoices/ports/inbound"
	"github.com/techsavvyash/groot/httpx"
)

type PlansResponse struct {
	Counts []int64 `json:"counts" nullable:"false"`
}
type PlansOutput struct{ Body PlansResponse }

func listPlans(plans inbound.PlanLister) func(context.Context, *struct{}) (*PlansOutput, error) {
	return func(ctx context.Context, _ *struct{}) (*PlansOutput, error) {
		counts, err := plans.Counts(ctx)
		if err != nil {
			return nil, httpx.Public(ctx, err, inbound.ErrStore)
		}
		return &PlansOutput{Body: PlansResponse{Counts: counts}}, nil
	}
}
```

Huma derives the two operation schemas from these signatures. The response omits the outer Body field. Groot must install its shared error model before registering either route. The native Errors list records status codes. See the [generated OpenAPI output](books.huma.openapi.json) for the resulting response schemas.

## 4. Compose two services in MCP

Use the official SDK's typed mcp.AddTool. The local adapter package is named mcptools so mcp refers to the SDK. The proposed mcpx.Public helper performs catalog lookup and returns a safe error result. The [isolated experiment](mcp-experience.md) used a local mapper and receiving middleware. See [tool discovery](books.mcp.tools.json) and the [successful call](books.mcp.result.json).

**internal/invoices/adapters/inbound/mcp/tools.go**

```go
package mcptools

import (
	"example.com/books/internal/invoices/ports/inbound"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

type Handler struct {
	preview inbound.Previewer
	plans   inbound.PlanSplitter
}

func NewHandler(p inbound.Previewer, s inbound.PlanSplitter) *Handler { return &Handler{p, s} }

func (h *Handler) Register(server *mcp.Server) {
	mcp.AddTool(server, &mcp.Tool{
		Name:        "preview_payment_plan",
		Description: "Preview an invoice in INR paise and split the discounted total into payments. No invoice is issued.",
		Annotations: &mcp.ToolAnnotations{ReadOnlyHint: true},
	}, h.PreviewPlan)
}
```

**internal/invoices/adapters/inbound/mcp/preview_plan.go**

```go
package mcptools

import (
	"context"

	"example.com/books/internal/invoices/domain"
	"example.com/books/internal/invoices/ports/inbound"
	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/techsavvyash/groot/mcpx"
)

type PlanInput struct {
	Units    int64 `json:"units" jsonschema:"Number of units (1 to 100000)"`
	Price    int64 `json:"price_paise" jsonschema:"Unit price in INR paise (1 to 1000000000)"`
	Payments int64 `json:"payments" jsonschema:"Requested payment count under current store policy"`
}
type PlanOutput struct {
	Total       int64   `json:"total_paise" jsonschema:"Discounted total in INR paise"`
	Instalments []int64 `json:"instalments_paise" jsonschema:"Individual payments in INR paise"`
}

func (h *Handler) PreviewPlan(ctx context.Context, _ *mcp.CallToolRequest, in PlanInput) (*mcp.CallToolResult, PlanOutput, error) {
	t, err := h.preview.Calculate(in.Units, in.Price)
	if err != nil {
		return mcpx.Public(ctx, err, domain.ErrInvalidLine), PlanOutput{}, nil
	}
	a, err := h.plans.Split(ctx, t.Total, in.Payments)
	if err != nil {
		return mcpx.Public(ctx, err, inbound.ErrPlan, inbound.ErrStore), PlanOutput{}, nil
	}
	return nil, PlanOutput{Total: t.Total, Instalments: a}, nil
}
```

The MCP handler combines two independent calculations. It knows neither the 5% rule nor how a remainder is distributed. If accepting a plan ever writes business state, create one application operation to own that change.

## 5. Test the rules without starting Groot

**internal/invoices/domain/price_test.go**

```go
package domain

import "testing"

func TestPrice(t *testing.T) {
	for _, tc := range []struct{ qty, unit, want int64 }{
		{9, 10000, 90000},
		{10, 10000, 95000},
		{12, 10000, 114000},
		{11, 101, 1056},
	} {
		got, err := Price(tc.qty, tc.unit)
		if err != nil || got.Total != tc.want {
			t.Fatalf("%+v got %+v, %v", tc, got, err)
		}
	}
	if _, err := Price(0, 10000); err != ErrInvalidLine {
		t.Fatal("expected invalid line")
	}
}
```

**internal/invoices/app/plans_test.go**

```go
package app_test

import (
	"context"
	"errors"
	"example.com/books/internal/invoices/adapters/outbound/memory"
	"example.com/books/internal/invoices/app"
	"example.com/books/internal/invoices/ports/inbound"
	"slices"
	"testing"
)

func TestPlans(t *testing.T) {
	ctx := context.Background()
	p := app.NewPlans(memory.NewPlans())
	got, err := p.Split(ctx, 100, 3)
	if err != nil || !slices.Equal(got, []int64{34, 33, 33}) {
		t.Fatalf("got %v, %v", got, err)
	}
	if _, err := p.Split(ctx, 100, 2); !errors.Is(err, inbound.ErrPlan) {
		t.Fatal("expected unsupported plan")
	}
}
```

## 6. What Groot assembles

Equivalent generated calls for combined mode, with lifecycle handling omitted.

```go
preview := app.NewPreview()
plans := app.NewPlans(memory.NewPlans())

httpapi.NewHandler(preview).Register(api)
httpapi.RegisterPlans(api, plans)
mcptools.NewHandler(preview, plans).Register(server)
```

The same Preview instance serves HTTP and MCP. Only the HTTP router knows paths. Only the MCP server knows tool names. The plain Go application services are immutable and safe to share in this example.

## 7. Acceptance checks for a future runtime

| Scenario | Expected observation |
| --- | --- |
| Preview 12 units at 10000 paise | HTTP and MCP return 114000 paise. Three payments sum to that total. |
| Send a zero quantity | HTTP 422 and a safe MCP tool error. No payment calculation. |
| Request two payments | MCP returns a plan error. The HTTP invoice preview remains available. |
| Remove NewPlans from the module | Wiring reports both RegisterPlans and mcptools.NewHandler as unsatisfied consumers. |
| Register a duplicate method and path | Startup fails before listening. |
| Add a PDF preview tool later | Add its constructor and registration without modifying pricing or HTTP. |

---

[Design overview](index.md) · [Previous chapter](architecture.md) · [Next chapter](wiring.md)
