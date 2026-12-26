---
title: "11 · Typed configuration"
---

# Configuration without mutable globals

**Design target.** Developers declare typed keys. Operators supply values externally. Groot validates a snapshot and exposes read-only access to the consuming code. The current runtime supports environment settings for the host. File loading, provider selection and reload are planned.

| Location | Owner and purpose |
| --- | --- |
| `groot.yaml` | Project language and tooling preferences |
| `internal/payments/config.go` or `src/modules/payments/config.ts` | Typed definitions, constraints, defaults and lifecycle |
| `config/default.yaml` | Shared deployment defaults |
| `config/development.yaml`, `test.yaml` or `production.yaml` | Environment overrides in the same directory |
| `config/local.yaml` | Ignored developer overrides, development only |
| `.env.example` | Key names without secret values |

Resolve from lowest to highest priority. Start with declaration defaults, overlay shared YAML, environment YAML, development-only local overrides, external provider values and finally environment variables. Keep secrets out of source, effective-value reports and IR snapshots.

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

Switching deployment configuration changes which provider the binary constructs. Moving stored data, verifying consistency and rolling back remain separate operational work.

## Read and update business policy

For `payments.max_amount` declare a positive integer with a default and a reload policy. Inject a policy port into the Go service or a typed Context service into the Effect application. Do not expose a setter. Go package variables are assignable, so a generated accessor with private state is preferable to exporting the current value.

Validate an entire replacement snapshot before atomic publication. Each operation reads a consistent snapshot. Retain the previous snapshot if validation fails. Sensitivity is independent of reload policy. Routes, selected repositories and other graph-shaping settings stay fixed for the process lifetime.

A route built from a configured prefix and `/payments` should retain a symbolic concatenation in the IR. This allows inspection without credentials. Resolve the effective deployment route before checking for runtime collisions.

## Planned tooling

`groot config sync` should preserve existing comments and values, add missing non-secret keys, refresh editor schemas and report obsolete keys. Validation and explanation commands should display value provenance and redact sensitive fields at every layer. These are design targets, separate from the CLI commands available today.
