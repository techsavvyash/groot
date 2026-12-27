---
title: "G · Shipping alternative"
---

# Earlier design alternative — Shipping

Earlier alternative · Design exercise only

This shipping sketch preserves the independent-handler comparison. For current provider declarations and registration, see [Modules and providers](providers.md) and [Generate a feature](generation.md).

**The test for this design is a change request.** An HTTP client can request a shipping quote. A second team wants an MCP tool comparing delivery prices and arrival times. Can we add the tool without touching the HTTP endpoint, the pricing logic or the application entry point?

The examples show the Go a developer would see after scaffolding. Imports and package declarations are omitted. All Groot identifiers and CLI commands are proposed. The example uses a domestic delivery service with one currency, two service levels and illustrative prices.

## 1. Start empty

```sh
groot new shipping --module example.com/shipping
cd shipping
groot dev
```

Expected local experience, with proposed defaults.

```text
shipping   ready
HTTP       http://127.0.0.1:8080/healthz
MCP        http://127.0.0.1:8080/mcp    0 tools
```

The first command creates a runnable Go module and a root feature called shipping. The developer can stop the process, add features, and run it again. A health check and an empty tool list are enough to verify startup. No product endpoints are public by default.

## 2. Work backwards from the clients

| | HTTP client | MCP client |
| --- | --- | --- |
| Intent | Price one delivery | Compare both delivery options |
| Contract | POST /quotes | compare_shipping_options |
| Input | `{"grams":750,"level":"express"}` | `{"weight_grams":750}` |
| Result | `{"amount_paise":15000,"currency":"INR"}` | `{"options":[{"level":"standard","paise":8000,"days":4},{"level":"express","paise":15000,"days":2}]}` |
| Application dependencies | Quote | Quote and Estimate |

Both clients must receive the same express price. They can have different field names, output structures and interactions. The example assumes public local operations. A protected operation would additionally receive a verified actor and enforce its own access policy.

## 3. Write Quote before choosing a controller

```sh
groot generate service shipping/quote
```

The generator creates a service file and a test, then registers the constructor. The developer supplies the method signature, types and rules. Here the rule is a fixed price per started kilogram up to a 20 kg parcel limit.

**internal/shipping/app/quote.go**

```go
type Quote struct{}

func NewQuote() *Quote { return &Quote{} }

type Parcel struct {
    Grams int
    Level string
}

var ErrInvalidParcel = errors.New("invalid parcel")

func (*Quote) Price(p Parcel) (int, error) {
    if p.Grams < 1 || p.Grams > 20_000 {
        return 0, ErrInvalidParcel
    }
    kg := (p.Grams + 999) / 1000
    switch p.Level {
    case "standard":
        return kg * 8000, nil
    case "express":
        return kg * 15000, nil
    default:
        return 0, ErrInvalidParcel
    }
}
```

**internal/shipping/app/quote_test.go**

```go
func TestQuoteRoundsUp(t *testing.T) {
    got, err := NewQuote().Price(Parcel{Grams: 1001, Level: "express"})
    if err != nil || got != 30000 {
        t.Fatalf("got %d paise, %v", got, err)
    }
}
```

Run `go test ./internal/shipping/app`. The test needs no framework setup. A pure calculation can have a natural method name and signature. Pass a context explicitly when an operation needs cancellation or I/O. If parcel rules grow or become shared, extract a domain value object behind the same application method.

## 4. Attach HTTP

```sh
groot generate http shipping/quote
```

**internal/shipping/adapters/inbound/httpapi/quote.go**

```go
type quoteRequest struct {
    Grams int    `json:"grams"`
    Level string `json:"level"`
}

type quoteResponse struct {
    AmountPaise int    `json:"amount_paise"`
    Currency    string `json:"currency"`
}

func NewQuoteRoute(quote *app.Quote) httpx.Route {
    return httpx.Post("/quotes", func(ctx context.Context, in quoteRequest) (quoteResponse, error) {
        price, err := quote.Price(app.Parcel{Grams: in.Grams, Level: in.Level})
        if errors.Is(err, app.ErrInvalidParcel) {
            return quoteResponse{}, httpx.Invalid("invalid parcel")
        }
        if err != nil {
            return quoteResponse{}, err
        }
        return quoteResponse{AmountPaise: price, Currency: "INR"}, nil
    })
}
```

The route constructor is the controller for this single interaction. Its parameters are dependencies supplied once. The inner handler receives request-scoped values on each invocation. Groot handles decoding, cancellation, JSON encoding, a safe default for unexpected errors and the mapping from a declared invalid input to HTTP 400. The application never sees HTTP types.

## 5. Add MCP without changing HTTP

```sh
groot generate service shipping/estimate
groot generate mcp shipping/compare
```

**internal/shipping/app/estimate.go**

```go
type Estimate struct{}

func NewEstimate() *Estimate { return &Estimate{} }

func (*Estimate) Days(level string) (int, error) {
    switch level {
    case "standard":
        return 4, nil
    case "express":
        return 2, nil
    default:
        return 0, ErrInvalidParcel
    }
}
```

**internal/shipping/adapters/inbound/mcp/compare.go**

```go
type compareInput struct {
    Grams int `json:"weight_grams"`
}

type option struct {
    Level string `json:"level"`
    Paise int    `json:"paise"`
    Days  int    `json:"days"`
}

type comparison struct {
    Options []option `json:"options"`
}

func NewCompareTool(quote *app.Quote, estimate *app.Estimate) mcpx.Tool {
    return mcpx.NewTool(
        "compare_shipping_options",
        "Compare standard and express delivery in India. Prices are in INR paise.",
        func(ctx context.Context, in compareInput) (comparison, error) {
            var out comparison
            for _, level := range []string{"standard", "express"} {
                price, err := quote.Price(app.Parcel{Grams: in.Grams, Level: level})
                if errors.Is(err, app.ErrInvalidParcel) {
                    return comparison{}, mcpx.Invalid("invalid parcel")
                }
                if err != nil {
                    return comparison{}, err
                }
                days, err := estimate.Days(level)
                if err != nil {
                    return comparison{}, err
                }
                out.Options = append(out.Options, option{Level: level, Paise: price, Days: days})
            }
            return out, nil
        },
    )
}
```

Groot derives the proposed tool input schema from the Go input type, checks arguments and maps structured results and failures to MCP. The controller chooses which two options to show and how to present them. If eligibility or ranking becomes a business decision, move that decision into an application operation. Only the tool is registered with MCP. Neither service method becomes a tool automatically.

**Change footprint.** Adding MCP introduces Estimate, Compare, their tests and registration entries. Quote, the HTTP route and main stay untouched. A parity test should call both transports with 750 grams and check the express amount. A second test should verify that zero grams fails on both, using each transport's error format.

## 6. See what was registered

**internal/shipping/module.go** after scaffolding both interactions

```go
var Module = groot.Module{
    Name: "shipping",
    Providers: groot.Providers(
        app.NewQuote,
        app.NewEstimate,
    ),
    Controllers: groot.Controllers(
        httpapi.NewQuoteRoute,
        mcp.NewCompareTool,
    ),
}
```

This is the feature's index. Generators insert each declaration once. Developers may also register ordinary constructors by editing the list. Removing a controller declaration removes that interaction from the next build. Wiring reads the declarations and never rediscovers removed controllers by searching for naming patterns.

Providers resolve by type. Controllers are additive registrations, so many constructors can return an HTTP route or MCP tool. Duplicate public identifiers are errors. If two constructors provide the same application dependency, Groot requires an explicit choice. Imports and exports become relevant only when a second feature needs another module's capability.

## 7. What a developer should never have to wire by hand

The intended result of assembly for the combined mode is equivalent to the following abbreviated Go. This illustrates ownership and sharing, without prescribing a generator implementation.

```go
quote := app.NewQuote()
estimate := app.NewEstimate()
httpHost.Register(httpapi.NewQuoteRoute(quote))
mcpHost.Register(mcp.NewCompareTool(quote, estimate))
```

In HTTP-only mode, Estimate is unused and should never be constructed. If its declaration is missing in combined mode, the developer should get a diagnostic such as the following.

```text
shipping/adapters/inbound/mcp/compare.go
NewCompareTool requires *app.Estimate
No provider registered in shipping. Check internal/shipping/module.go.
```

## 8. Decide the public API before the engine

| Proposed default | What it buys | Cost to review |
| --- | --- | --- |
| A constructor returning one typed route or tool | Registration and handler live together. Dependencies are visible per interaction. | Larger controllers may prefer a struct with methods for several routes. |
| Plain Go services with natural methods | Business tests need only constructors. | No universal invocation signature for decorators. |
| An explicit module index maintained by generators | A developer or agent can find all registered capabilities in one file. | Generators must safely edit a Go declaration. |
| Typed transport inputs and outputs | Protocol-specific schemas stay outside the core. | Some similar fields appear in multiple structs. |
| Generated wiring | Inspectable startup and early diagnostics. | Regeneration and drift checks become part of development. |

The first decision to settle is the controller authoring style. The same services and client contracts could also support a grouped controller with a constructor, a route list and named handler methods. The single-interaction style above minimizes the work for adding one endpoint and makes dependencies specific to each handler.

---

[Design overview](documentation.md) · [Previous chapter](mcp-experience.md)
