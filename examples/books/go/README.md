# books

This Groot service uses Go packages. Run commands from this directory.

## Get started

Install project dependencies with `go mod download`, then run the development server.

```sh
groot wire
groot check
groot dev
```

Use `groot test`, `groot build` and `groot doctor` to verify and package the service. `groot run` starts the checked application. The [Groot quickstart](https://groot-docs.vercel.app/quickstart) explains the full workflow.

## Work on a feature

Find domain rules, application services, ports and adapters under `internal/<module>`. Native module and bootstrap declarations choose providers and transports. Keep generated wiring under Groot's control. The following example creates a feature using names that are not already in the project.

```sh
groot generate module tracking
groot generate service tracking/lookup --dry-run
groot generate service tracking/lookup
groot generate http tracking/lookup
groot wire
```

Use different names if `tracking` already exists. Add MCP registrations as needed. Typed settings live with their modules. Run `groot config sync` after changing them and use `groot config validate` to check a deployment. Shared defaults are in `config/default.yaml` and local overrides belong in `config/local.yaml`. Supply secrets through the environment.

## Contracts and deployment

Use `groot routes --json`, `groot openapi --json` and `groot mcp tools --json` to inspect public contracts. `groot contracts export` writes reviewable API documents. Choose transport profiles and access policies for deployment, use a non-local listener only with an access policy, and validate configuration before production. See `AGENTS.md` for the project agent guide.

When this project contains `.groot/runtime`, that directory carries its pinned Groot runtime for portable builds. Local runtime dependencies require the referenced toolkit to remain available. Install application dependencies from the project manifests and lockfiles.

## Try Books Preview

The memory catalog is active by default. Start the checked service with `groot run`, then send an invoice preview and list the payment counts.

~~~sh
curl -sS http://127.0.0.1:8080/v1/invoices/preview \
  -H 'Content-Type: application/json' \
  -d '{"quantity":12,"unit_price_paise":10000}'
curl -sS http://127.0.0.1:8080/v1/payment-plans
~~~

The discounted total is 114000 paise, with payment counts 1 and 3. Connect an MCP client to `http://127.0.0.1:8080/mcp` and call `preview_payment_plan` with `{"units":12,"price_paise":10000,"payments":3}` to get three instalments of 38000 paise each.

To use the PostgreSQL catalog, review the migration with `groot migrate plan --schema public`. Supply `GROOT_MIGRATION_DSN` to `groot migrate apply --schema public --expect <plan-id>`, then run `groot migrate verify --schema public`. The migration creates the catalog and seeds the same payment counts as memory. Set `GROOT_INVOICES__CATALOG__PROVIDER=postgres` and supply `GROOT_INVOICES__POSTGRES__DSN` using a role with SELECT access to `invoices_payment_plans`. Preview requests never write to the catalog.

Use `groot test` for memory-backed native tests. Set `GROOT_TEST_POSTGRES` to a disposable, migrated Books database to also run the native PostgreSQL integration test.
