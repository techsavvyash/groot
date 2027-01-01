---
title: "Switch providers"
---

# Select a storage provider

Use a provider family when one port has several implementations. A normal build reads a typed selector at startup. A fixed build includes the selected candidate for that family.

## Add PostgreSQL beside memory

Continue from [the rate lookup](adapters.md) with an existing `shipping/catalog` family, a default memory adapter and a `Rates` port.

```sh
groot generate adapter outbound shipping/postgres \
  --family catalog --driver postgres
groot wire
groot config sync
groot inspect providers --json
groot config explain shipping.catalog.provider
```

Look for `provider:shipping/catalog/memory` and `provider:shipping/catalog/postgres`. The generator adds the SQL adapter, its migration, and a connection setting required when PostgreSQL is active. You can still run the memory provider without a database.

## Choose at startup

Set the selector in `config/default.yaml` or a deployment-specific override. Merge it with existing keys.

```yaml
shipping:
  catalog:
    provider: memory
```

An environment value takes precedence over the YAML. This example starts the service with memory selected.

```sh
GROOT_SHIPPING__CATALOG__PROVIDER=memory groot run
```

To use PostgreSQL, stop the service. [Review and apply the migration](migrations.md#review-and-apply-migrations) to the target database. Supply the service connection through `GROOT_SHIPPING__POSTGRES__DSN`. Use a separate `GROOT_MIGRATION_DSN` for the migration role.

```sh
GROOT_SHIPPING__CATALOG__PROVIDER=postgres groot run
```

Restart to switch implementations. The application acquires the selected provider and shares it across consumers. Moving data between stores is a separate operation. An in-memory catalogue starts empty after a restart.

## Choose at build time

With the [current development CLI](quickstart.md#using-go), you can pin a candidate when packaging. The family ID uses a slash here. The configuration key uses dots.

```sh
groot build --provider shipping/catalog=memory
```

A fixed artifact cannot be switched to another candidate by changing an environment variable. To regain a configurable startup choice, run `groot build` without the pin. For several families, repeat `--provider` once per family you want to fix.

## Check your choice

- `groot test --provider shipping/catalog=memory` runs the selected provider tests.
- `groot test --all-providers` includes PostgreSQL. Provide a disposable test database as described in the [testing guide](testing.md#test-a-provider).
- `groot inspect providers --env test --json` shows the graph for that environment.

See [provider construction](providers.md#construction-invariants) for shared instances and [Books](books-preview.md#6-switch-to-postgresql) for a populated catalogue.
