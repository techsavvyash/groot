---
title: "06 · Typed configuration"
---

# Configuration without mutable globals

Define keys in native code. Supply deployment values through YAML, a provider or the environment. The CLI reads declarations statically and the runtime validates a snapshot. Keep the mutable store at the composition root.

| Location | Owner and purpose |
| --- | --- |
| `groot.yaml` | Project language, tooling preferences and optional [generation plan](planning.md) |
| `internal/payments/config.go` or `src/modules/payments/config.ts` | Typed definitions, constraints, defaults and lifecycle |
| `config/default.yaml` | Shared deployment defaults |
| `config/development.yaml`, `test.yaml` or `production.yaml` | Environment overrides in the same directory |
| `config/local.yaml` | Ignored developer overrides, development only |
| `.env.example` | Key names without secret values |

Resolve from lowest to highest priority. Start with declaration defaults, overlay shared YAML, environment YAML, development-only local overrides, external provider values and finally environment variables. Keep secrets out of source, effective-value reports and IR snapshots.

## Try it from a new service

The scaffold includes `groot.yaml`, `config/default.yaml`, a list of ignored files and an agent guide. The [project schema](https://groot.techsavvyash.dev/spec/project/v2/project.schema.json) covers the project header and optional `plan`. Groot leaves generation instructions out of the deployment profile in `dist/app/groot.yaml`. This service uses the standard configuration directory.

```yaml
version: 2
name: checkout
language: go
transports:
  http: { enabled: true }
  mcp: { enabled: true }
generators:
  module: { layout: split }
config:
  directory: config
  format: yaml
```

Run `groot generate service payments/charge` and add one file for the target language. The selector describes a configuration value. Register a [provider family](providers.md) separately to bind the selected implementation.

### Go

Create `internal/payments/config.go`.

```go
package feature

import c "github.com/techsavvyash/groot/runtimes/go/config"

var maxAmount = c.Int64("max_amount", c.Default(int64(100000)), c.Min(1), c.Reloadable())
var storage = c.Provider[any]("storage.provider", c.Values("memory", "postgres"), c.Default("memory"))

var Config = c.Group("payments", maxAmount, storage)
```

The Go composition layer can read `maxAmount.Get(snapshot)`. Use `Lookup` to distinguish an unset optional key from an explicit zero. Expose a policy method with a business name to the application. Keep the key and runtime import in the composition layer.

### Effect TypeScript

Create `src/modules/payments/config.ts`.

```typescript
import { Config } from "@groot/typescript-runtime"

export const Settings = Config.group("payments", {
  maxAmount: Config.int64("max_amount", {
    default: 100000, min: 1, lifecycle: "reloadable"
  }),
  storage: Config.provider("storage.provider", {
    values: ["memory", "postgres"], default: "memory"
  })
})
```

An Effect can acquire a store with `yield* Config.make(Settings, { strict: true })`. Read `yield* store.service.snapshot` once per operation. The amount is a `bigint`. Use an exact decimal string when exchanging an amount beyond JavaScript's safe integer range. Secrets use Effect's `Redacted` type.

If a request needs both the value and its provenance, pin one version. The generated handler provides a pinned service to a request. Manually composed Effects can do the same.

```typescript
const requestSettings = yield* store.service.pin
const snapshot = yield* requestSettings.snapshot
const amount = snapshot.maxAmount
const origin = yield* requestSettings.explain("payments.max_amount")
```

In Go, the runtime attaches a pinned snapshot to each admitted request. Registration callbacks can receive a startup snapshot for graph-shaping settings. For manually composed request boundaries, pin the context before calling the handler and read both the value and its source from the resulting snapshot.

```go
ctx = store.Pin(ctx)
if snapshot, ok := c.FromContext(ctx); ok {
    amount := maxAmount.Get(snapshot)
    origin, present := snapshot.Explain("payments.max_amount")
    // Use amount, origin, and present within this operation.
    _, _, _ = amount, origin, present
}
```

The snapshot's `Explain` method includes the winning source. Sensitive entries expose a redacted marker. Changes to startup-only fields require a restart. When an update is invalid, readers keep the entire prior version.

The [shared native tests](https://github.com/techsavvyash/groot/blob/main/tests/config/native.py) exercise precedence, aliases, exact integers, conditional credentials, YAML shape and redacted explanations. An empty `GROOT_ENV` selects development. The names `local` and `default` are reserved for overlay files. An explicitly quoted integer is a string in YAML. A higher-priority source can replace it before the winning value is validated.

### Check the result

```sh
groot config list --json
groot config sync
groot config validate --env production
GROOT_PAYMENTS__MAX_AMOUNT=60000 groot config explain payments.max_amount --json
groot config diff development production
groot config schema
```

`list` prints the [configuration definitions](https://groot.techsavvyash.dev/spec/config/v1/definitions.schema.json). `sync` preserves existing values and comments, fills missing non-secret defaults, updates `config/schema.json` for editors and writes environment names in `.env.example`. Review obsolete keys before deleting them. `schema` prints the editor schema. `validate` checks the effective configuration including required secrets. `explain` reports a field's source and presence. `diff` compares effective sources and values, so an environment variable may override both files.

For a conditional secret, declare a separate `postgres` group. Use `c.Secret("dsn", c.RequiredWhen("payments.storage.provider", "postgres"))` in Go or `Config.secret("dsn", { required: true, when: { key: "payments.storage.provider", equals: "postgres" } })` in Effect. Supply the credential as `GROOT_POSTGRES__DSN` through the deployment environment. Keep it out of shell history and committed YAML.

## Select a storage implementation

```yaml
# config/production.yaml
payments:
  storage:
    provider: postgres
postgres:
  max_connections: 30
```

Declare `payments.storage.provider` as a startup-only selector whose valid values come from the [repository family](providers.md). An environment override such as `GROOT_PAYMENTS__STORAGE__PROVIDER=memory` changes the next startup. Only the Postgres branch requires its connection secret. An invalid name or missing active credential must fail before acquiring resources. No automatic fallback to an empty memory store.

A plain build routes each family through its startup selector. To ship a single choice, [fix the provider at build time](providers.md#fix-a-provider-at-build-time) with `groot build --provider payments/repository=postgres`. A conflicting deployment value fails startup. Moving stored data, verifying consistency and rolling back remain separate operational work.

## Read and update business policy

For `payments.max_amount` declare a positive integer with a default and a reload policy. Inject a policy port into the Go service or a typed Context service into the Effect application. Do not expose a setter. Go package variables are assignable. Keep key declarations separate from the pinned snapshot and read policy through an injected dependency.

Validate an entire replacement snapshot before atomic publication. Each operation reads a consistent snapshot. Retain the previous snapshot if validation fails. Sensitivity is independent of reload policy. Routes, selected repositories and other graph-shaping settings stay fixed for the process lifetime.

## Startup route paths and tool names

Use public startup string keys for addresses that vary by deployment. In Go, declare an adapter-owned key such as `var Prefix = config.String("route_prefix", config.Default("/v1"))`. Include `httpapi.Prefix` in the feature's `config.Group("payments", ...)`. Add a `config.Snapshot` parameter to the registered callback and set the Huma operation's `Path` to `Prefix.Get(settings) + "/payments"`. An MCP registration can similarly use `ToolName.Get(settings)` as the native tool name.

An Effect handler can reference a key in its exported metadata. Declare both keys through the module's `Settings` group with public string defaults.

```typescript
// HTTP handler
export const Metadata = {
  path: { concat: [{ config: "payments.route_prefix" }, "/payments"] }
} as const

// MCP handler in a separate file
export const Metadata = {
  toolName: { config: "payments.tool_name" }
} as const
```

Run `groot wire` after changing declarations. HTTP header bindings belong to the native request schema, such as a Huma input field tagged `header:"X-Request-ID"`. They describe incoming request data. Startup address expressions govern HTTP paths and MCP names.

```sh
groot routes --json
groot routes --env production --json
groot openapi --env production --json
groot mcp export --env production
```

Static IR preserves symbolic references. Contract export without an environment uses declaration defaults, which keeps tracked contracts and builds reproducible. An explicit environment resolves referenced public startup keys through configuration precedence. Sensitive and reloadable keys cannot appear in an address. The startup and deployment checks reject invalid addresses and collisions after resolution.

## Verify the contract

Run `python3 tests/config/check.py` from the framework checkout. It compiles the CLI and compares both languages against [the same definitions](https://github.com/techsavvyash/groot/blob/main/tests/config/definitions.json). The fixtures deliberately fail if static inspection executes application initialization. See the [acceptance matrix](implementation.md) for the runtime tests.
