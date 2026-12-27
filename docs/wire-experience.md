---
title: "A · Wire study"
---

# Wire and the developer experience

> This appendix records the original library experiment. For commands that work with the installed CLI, see the [quickstart](quickstart.md) and [feature generation](generation.md).

> For current decisions on declarations and shared instances, see [Modules and providers](providers.md). This chapter preserves the earlier design and examples.

**Recommendation** — use [GoForj Wire](https://github.com/goforj/wire/tree/v1.4.0) without a fork or a Groot-specific provider API. Keep its native provider set visible to developers. Automate injector templates, transport mounting and verification. The [wiring design](wiring.md) shows the resulting application boundaries.

## What the developer edits

A new Books developer should know four paths.

| Task | Author edits | Groot should maintain |
| --- | --- | --- |
| Change discount behavior | domain/price.go and tests | Nothing in the wiring |
| Add an existing dependency | Constructor signature and direct unit tests | Regenerate the necessary constructor calls |
| Introduce a new capability | app/ file, constructor and tests | Insert the constructor into providers.go during scaffolding |
| Add a storage implementation | Adapter and binding in providers.go | Rebuild all affected injectors |
| Add a route to an existing handler | adapters/inbound/httpapi/routes.go and the operation file | Refresh contracts. No injection changes unless dependencies changed. |
| Add a new handler | Its constructor, methods and registrations | Insert the handler in module.go and refresh host-specific roots |

For example, a developer adds an application-owned rate policy. The business code uses plain types.

```go
type Rate int
func NewRate() Rate { return 5 }

type Preview struct { rate Rate }
func NewPreview(rate Rate) *Preview { return &Preview{rate: rate} }
```

This illustrates constructor injection only. The pricing formula is separate. Add app.NewRate once to the existing provider set. The proposed CLI does this when it generates the service. When writing by hand, edit the set directly. Wire never auto-registers arbitrary New functions.

```go
//go:build wireinject

package invoices

import (
    "example.com/books/internal/invoices/adapters/outbound/memory"
    "example.com/books/internal/invoices/app"
    "example.com/books/internal/invoices/ports"
    "github.com/goforj/wire"
)

var Providers = wire.NewSet(
    memory.NewPlans,
    wire.Bind(new(ports.PlanStore), new(*memory.Plans)),
    app.NewRate,
    app.NewPreview,
    app.NewPlans,
)
```

The generated calls change from `preview := app.NewPreview()` to the following in each reachable profile.

```go
rate := app.NewRate()
preview := app.NewPreview(rate)
```

**Where this feels different from NestJS.** The provider list is explicit and inspectable. No annotations, field injection or container lookup. A developer still has to choose a concrete implementation. Wire cannot infer that two string parameters mean database DSN and API URL. Use distinct domain-specific types or a typed configuration struct. Use constructors with distinct result types for handlers that need to coexist in a graph.

**Editor trade-off.** Build-tagged provider files may appear inactive in a default editor configuration. Offer a generation-focused editor configuration with the wireinject tag. Keep CLI diagnostics usable without editor customization. Keep regular service code free of the tag.

## Native CLI versus Groot

These are native commands exercised in a temporary Go module using the v1.4.0 tool. No Groot CLI exists yet.

```sh
go get -tool github.com/goforj/wire/cmd/wire@v1.4.0
go tool wire show ./internal/invoices
go tool wire check ./cmd/service
go tool wire gen -generate_command="go tool wire" ./cmd/service
go tool wire diff -generate_command="go tool wire" ./cmd/service
go test ./...
```

- **groot new** should pin the tool in go.mod. No global installation or floating latest version.
- **groot dev** should regenerate host roots when declarations change, run Wire gen, check the application and launch the new build only on success. Use a single development watcher. Wire already offers watch mode for DI-only work.
- **groot check** should validate the Groot-owned injector inputs in memory before checking Wire output. A stale input plus stale output can agree with each other. Use check for resolution diagnostics and diff for generated file drift. Keep original messages and source locations. Align generation flags across local and CI commands.
- **groot inspect** can use Wire show for native provider locations. Groot supplies module and route context.
- **Standard Go** builds and tests should work from committed generated files. After initial generation the emitted go:generate directive also worked. It cannot bootstrap a missing generated file.

## What was tested

Temporary module on macOS arm64 using the [Books Preview](books-preview.md) domain, application, port and memory adapter. Minimal typed HTTP and MCP consumers exercised the same constructor dependencies. They did not open listeners or implement the transport protocols. An additional test used fake resources to check cleanup. The experiments did not implement Groot, PostgreSQL, a watcher or a deployment pipeline.

| Experiment | Observed result | Implication |
| --- | --- | --- |
| HTTP, MCP and combined injectors | All three generated and passed tests for a total of 114000 paise and instalments of 38000. Combined HTTP and MCP received the same Preview pointer. The direct registration dependency and MCP shared Plans. | Select one injector per process. Wire sharing is scoped to one injector invocation. |
| Preview-only root | Wire generated only Preview and its HTTP consumer, leaving Plans and the store unused inside the shared provider set. | Host-specific roots can prune infrastructure. |
| Unused constructor | An extra direct argument to wire.Build failed. An unused member of a referenced native set was accepted. | Share sets and keep direct root lists focused. |
| Storage substitution | Replaced memory with a second in-process adapter offering a six-payment option. Combined mode accepted six payments after regeneration. | Adapter constructor and binding changed together. No service edits. |
| Missing Rate | check failed with the constructor chain from Rate through Preview to the injector result. | Preserve backend diagnostics in the CLI. |
| Registered Rate with outdated generated file | check passed, diff failed, gen recovered and the tests passed. | Graph validity and generated freshness are separate checks. |
| Duplicate Rate and cyclic Plans/Preview | check failed with both provider locations or the cycle path. | Do not implement a parallel solver. |
| Native set inside a struct | wire.Build(invoices.Module.Providers, ...) failed with “unknown pattern”. Direct invoices.Providers worked. | Keep the native set separate from Groot module metadata. |
| Failing and successful startup | Failed construction cleaned up repository then pool. Success returned cleanup with the same order. | Groot should retain cleanup until shutdown. |
| Uniform injector signature | A root returning (T, func(), error) with no resources generated a no-op cleanup and nil error. | Generate this signature consistently so adding the first resource requires no startup edits. |
| Repeat and diff | Same flags produced unchanged output. Different generate_command flags changed only the header and failed diff. | Pin invocation flags in the CLI. |
| Runtime dependency check | go list -deps ./cmd/service and go version -m on the binary showed no Wire dependency. | The tool remains in go.mod, outside the running application's dependency graph. |
| Upstream test suite | go test ./... passed in a writable copy of the v1.4.0 module source. | Provides a baseline for considering a future patch. |

## Toolchain decision

| Configuration tested | Result |
| --- | --- |
| Go 1.24.3 with local toolchain, Wire v1.2.0 | Generation and Books and cleanup tests passed using plain gen. The generate_command flag was unrecognized. |
| Go 1.25.0, Wire v1.4.0 | Full experiment passed. Adding the tool to the temporary Go 1.24.3 module with automatic toolchain selection raised the go directive to 1.25.0. |

Prefer v1.4.0 for a new baseline if Go 1.25+ is acceptable. If 1.24 support is required, evaluate v1.2.0 against all supported build targets before committing to it. Keep one pinned combination initially. No workspace Go version was changed.

## Remaining risks

- A provider set is a type graph, not a module visibility system. Groot still needs explicit checks for cross-feature imports and exports.
- A Wire set is a generation marker. Passing a runtime list of functions to wire.Build is not a general extension mechanism. Prefer supported native declarations. See the [native provider and injector guide](https://github.com/goforj/wire/blob/v1.4.0/docs/guide.md).
- Exercise multiple feature modules and conflicting shared providers before freezing public conventions. Avoid creating a separate root per arbitrary transport subset. Test only the supported profiles.
- Check actual editor behavior, failed hot reload, fresh-checkout generation, environment configuration and cancellation during real server startup once implementation begins.
- Fork only for a reproduced blocker. Native bindings, profiles and cleanup covered the DI cases here. No patch was necessary.

## Follow-up verification of explicit dependencies and sharing

A fresh isolated module reproduced the earlier finding on GoForj Wire v1.2.0 with Go 1.24.3 and v1.4.0 with Go 1.25.0. This time the module was a named struct in a separate package with a Providers field typed as wire.ProviderSet. Each variant passed go build -tags wireinject before generation. Only the expression inside wire.Build changed.

| Input to wire.Build | Result on both versions |
| --- | --- |
| invoices.Module.Providers | Generation failed with unknown pattern |
| wire.NewSet(invoices.Module.Providers) | Same error on the nested expression |
| invoices.Providers | Generated and passed sharing tests |
| invoices.Nested declared as wire.NewSet(Providers) | Generated the same calls and passed sharing tests |

The [v1.4.0 expression parser](https://github.com/goforj/wire/blob/v1.4.0/internal/wire/parse.go#L722-L795) handles method selectors specially. Its [qualified identifier lookup](https://github.com/goforj/wire/blob/v1.4.0/internal/wire/parse.go#L868-L883) accepts an identifier or a name qualified by a package. In invoices.Module.Providers the receiver is itself a selector. Ordinary struct field access is valid Go, but Wire does not evaluate it as a provider set. A nested set and a nested field are different.

The successful variants injected a typed Config into a non-empty memory adapter, then injected its Store interface into a non-empty Preview. Two consumers took the same Previewer interface and the result also exposed the concrete Preview. Counters measured one store and one preview per call. Both consumers and the concrete reference pointed to the same preview. A second call with a different configuration created a separate graph. This is stronger evidence than the earlier pointer check on an empty Preview struct, since [distinct zero-size Go variables can share addresses](https://go.dev/ref/spec#Comparison_operators).

A separate v1.4.0 check used the updated Books listings. Wire constructed app.Plans once and passed that same pointer to both inbound.PlanLister and inbound.PlanSplitter. Application and domain tests passed. These were constructor and contract tests, without running transport servers.

**Design implication.** Use explicit package-level sets. For multiple modules, put shared infrastructure in one set and include it once in the root alongside feature sets. Let features request interfaces through constructors. Do not repeat the same binding in every module. Invoke one injector per application instance and retain its cleanup. Separate injectors, workers and replicas do not share instances.

---

[Design overview](documentation.md) · [Previous chapter](contracts.md) · [Next chapter](huma-experience.md)
