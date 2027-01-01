---
title: "02 · Generate a feature"
---

# From a private service to two public contracts

Create a fresh service using the [installation steps](quickstart.md). Use either language for this walkthrough. The same commands build a shipping module with a public quote, a second operation that uses two services and an independent comparison tool.

```sh
groot new dispatch --lang go
# For Effect use groot new dispatch --lang typescript instead
cd dispatch
groot generate module shipping --layout compact
groot generate config shipping
groot generate service shipping/quote
groot generate service shipping/tax
groot inspect --json
```

A service has a constructor or Effect acquisition, an inbound port, implementation, test and provider declaration. It is private to the application graph until explicitly exported or invoked by an adapter. At this point neither service has a public HTTP route or MCP tool.

## Keep one module entry point

A compact declaration is convenient when the feature is small. Switch to split declarations as the feature grows. The module still has one entry point.

```sh
groot refactor module shipping --layout split
groot inspect --json
```

| Owner | Go | Effect TypeScript |
| --- | --- | --- |
| Application | `internal/bootstrap/application.go` | `src/bootstrap/application.ts` |
| Available transports | `internal/bootstrap/transports.go` | `src/bootstrap/transports.ts` |
| Module entry | `internal/shipping/module.go` | `src/modules/shipping/module.ts` |
| Split service declarations | `internal/shipping/services.go` | `src/modules/shipping/services.ts` |
| Business rule | `internal/shipping/app/quote.go` | `src/modules/shipping/app/quote.ts` |
| Settings | `internal/shipping/config.go` | `src/modules/shipping/config.ts` |

The providers and ports keep their identities. Source locations can change. To move back, use `groot refactor module shipping --layout compact`. Inspect the diff before committing.

### Follow the application declaration

In Go the exported `bootstrap.Application` lists modules with `groot.Modules(shipping.Module)` and uses `Transports` from the adjacent file. In TypeScript the equivalent application holds one imported module and the transport declarations.

```typescript
import { Groot } from "@groot/typescript-runtime"
import { Module as Shipping } from "../modules/shipping/module.js"
import { Transports } from "./transports.js"

export const Application = Groot.application({
  name: "dispatch",
  modules: [Shipping],
  transports: Transports
})
```

In an Effect project, `src/index.ts` loads `src/bootstrap/composition.generated.ts`. The application and transport files are editable. Keep the exported constants statically readable. The compiler follows the named exports and the module-owned `Registrations` arrays in `adapters/inbound/http/registrations.ts` and `adapters/inbound/mcp/registrations.ts`. Each array lists the handlers for that transport. Removing a registration and running `groot wire` removes that exposure while keeping the service and its other handlers. An unused declaration elsewhere cannot expose the operation.

## Add adapters independently

```sh
groot generate port inbound shipping/preview
groot generate port outbound shipping/rates
groot generate adapter outbound shipping/memory --implements Rates --bind
groot generate service shipping/lookup --requires Rates
groot generate http shipping/quote
groot generate http shipping/estimate --uses Quote,Tax --controller Estimates --method PUT --path /v2/shipping/estimate
groot generate mcp shipping/compare --uses Quote --uses Tax --controller Estimates --name compare_shipping
groot wire
groot config sync
groot config validate --env test
groot check --json
groot inspect --full --json
```

An inbound port expresses what callers may request from a service. Bind a standalone inbound port to an existing implementation with `groot generate port inbound shipping/preview-quote --implementation Quote` when starting with a fresh port name. The outbound Rates interface expresses what the application needs from storage. The memory adapter binds Rates. The lookup service declares that dependency with `--requires Rates`. Supply multiple outbound ports in a comma-separated list. [Provider selection](providers.md) describes how to choose among implementations.

The standalone quote handler takes one service. The Estimates controller has two. The HTTP adapter publishes `PUT /v2/shipping/estimate` and the MCP adapter publishes `compare_shipping`. The native operation IDs remain `operation:shipping/estimate` and `operation:shipping/compare`. Neither publishes Tax by itself. Put cross-transport business decisions in the service. Keep parsing, output formatting and transport-specific orchestration in `adapters/inbound`.

The HTTP generator supports GET, POST, PUT, PATCH and DELETE with literal paths. For the introductory string service it uses a required `value` query parameter for GET and DELETE and a JSON body for POST, PUT and PATCH. Grouped handlers can share a controller while retaining separate contracts. See [typed contracts](contracts.md) and [startup address configuration](configuration.md).

For a service already bound to one inbound port, add another with `--implementation` on the inbound-port generator. Consumers of either port share the provider. Review [a plan](planning.md) before changing a populated project. Generators reject conflicting destinations and protect existing generated files.

### Generate from a typed port

When `--uses` names one unambiguous, supported method, Groot can derive a native adapter from its signature. It takes the method's parameter names for the request and puts the return value under `result`. This works for a method with no input, including an MCP tool with an empty argument object.

Run these commands inside either [Books starter](books-preview.md).

```sh
groot generate http invoices/estimate --uses Preview \
  --controller Invoices --method POST --path /v1/invoices/estimate
groot generate mcp invoices/available --uses PlanLister --name available_plans
groot wire
groot contracts export
groot test
```

A request with `quantity` and `unit_paise` goes through the existing pricing service. The new tool calls `PlanLister` and returns `{"result":[1,3]}`. No second service instance is needed. The [extension test](https://github.com/techsavvyash/groot/blob/main/tests/books/extensions.py) checks both generated contracts against running servers.

Review all derived fields before publishing. For ambiguous methods, sensitive data or a custom composition, define the public contract and mapping explicitly. In Go, edit the Huma structs and handler. In Effect, export `Input` and `Output` schemas, `handle` and optional `Metadata` with public names and failures. A project pinned to an earlier Effect runtime may need [a runtime upgrade](quickstart.md#upgrade-a-pinned-runtime) and `npm ci` for finite numeric schemas.

### Repair missing wiring

A missing generated injector or composition can make an otherwise valid service look incomplete. `groot check --json` identifies a missing tracked output with `GRT201` and its path. Run `groot wire` from the project root. Groot rebuilds the missing files in a temporary directory, checks the new wiring and the authored workflows there, and publishes the validated files together.

If you edited an owned generated file, save your work and move the intended behavior into the source declaration or handler first. Editing a generated file does not give Groot permission to overwrite it. Keep the ownership records in version control. If there is too little evidence to reconstruct a missing record, restore it from the project history.

In an Effect module, remove an entry from `registrations.ts` to disable a typed route. Keep the handler for a temporary change. Update any workflows that reference the operation in `groot.model.yaml` and review the `plan` in `groot.yaml` before running `groot wire`. Wiring rejects dangling workflow references. If you retire the handler too, wiring updates the generated controller exports it owns. Run `groot contracts export` and `groot contracts check`. To re-enable the route, restore its registration and related declarations and repeat those checks.

## Declare a public error

In the Books module, generate a discount failure that tells a form the highest permitted percentage.

```sh
groot generate error invoices/discount-limit --kind invalid --detail limit:integer
```

Declare the error on the handlers that can return it. The adapter supplies the approved value, such as `{"limit":15}`. See [public failures](contracts.md#public-failures) for Go and Effect examples, status codes and the exported contract. For malformed inputs, the host can also return [field paths](contracts.md#validation-fields) before calling a service.

## Build and move the service

```sh
groot version --json
groot test
groot build
groot doctor --json
```

| Output | Purpose |
| --- | --- |
| `dist/app/` | Application entry point, runtime dependencies and sanitized transport profile |
| `dist/contracts/` | Contract manifest and exported artifacts |
| `dist/groot/ir.json` | Versioned application model |
| `dist/groot/errors.json` | Error definitions |
| `dist/groot/manifest.json` | Entrypoint, project, CLI and runtime versions, source fingerprint, fixed provider choices and file checksums |
| `dist/groot/providers.json` | Only present when the build fixes one or more providers |

For a service with interchangeable adapters, `groot build` leaves selection to startup configuration. Use [`groot build --provider MODULE/FAMILY=CANDIDATE`](providers.md#fix-a-provider-at-build-time) to package a fixed choice. Each build replaces the previous managed output after validation.

Copy the entire `dist/app` directory to a compatible machine and run from that directory. Go builds are platform specific. Effect deployments require a compatible Node.js runtime. Supply deployment settings through the environment or mount a configuration directory at runtime. Build output excludes local overrides and secret values.

```sh
cd dist/app
GROOT_ENV=production GROOT_ADDR=127.0.0.1:8080 ./service
# For Effect use GROOT_ENV=production GROOT_ADDR=127.0.0.1:8080 node index.js
```

Check `/healthz` and make an application request. In production the documentation endpoint is disabled by default. In the source project, rerun `groot doctor` after copying or restoring build artifacts. If source has changed, rebuild. If a generated artifact was edited, preserve the edit separately and restore the original artifact before rebuilding. The delivery checks detect stale or modified files. Checksums alone do not establish who built a release.

## Evidence

The [generation test](https://github.com/techsavvyash/groot/blob/main/tests/generation/check.py) exercises both layouts, preserves a handwritten edit, verifies controller dependencies, checks failure paths and repeats wiring. The [delivery test](https://github.com/techsavvyash/groot/blob/main/tests/delivery/check.py) starts a copied application with no framework checkout in the deployment directory. It probes production documentation, disabled transports and a business operation. It also checks repeat builds and deliberately damages an artifact.
