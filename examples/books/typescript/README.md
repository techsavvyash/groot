# books

This Groot service uses TypeScript modules. Run commands from this directory.

## Get started

Install project dependencies with `npm ci`, then run the development server.

```sh
groot wire
groot check
groot dev
```

Use `groot test`, `groot build` and `groot doctor` to verify and package the service. `groot run` starts the checked application. The [Groot quickstart](https://groot-docs.vercel.app/quickstart) explains the full workflow.

## Work on a feature

Find domain rules, application services, ports and adapters under `src/modules/<module>`. Native module and bootstrap declarations choose providers and transports. Keep generated wiring under Groot's control. The following example creates a feature using names that are not already in the project.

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

## Books Preview

The memory catalog offers one and three payments. Preview twelve units at 10,000 paise each with `POST /v1/invoices/preview` and a JSON body of `{"quantity":12,"unit_price_paise":10000}`. The response total is 114,000 paise. `GET /v1/payment-plans` returns the available counts. The MCP tool `preview_payment_plan` accepts `{"units":12,"price_paise":10000,"payments":3}` and returns the total and three instalments. No invoice is issued.

The PostgreSQL catalog reads the same counts from `invoices_payment_plans`. Review the migration with `groot migrate plan --schema public --json` and apply the reviewed plan with `groot migrate apply --schema public --expect "$PLAN_ID"`. Supply `GROOT_MIGRATION_DSN` to the migration command using an appropriately scoped migration role. For the service, set `GROOT_INVOICES__CATALOG__PROVIDER=postgres` and supply `GROOT_INVOICES__POSTGRES__DSN`. The service validates the selected provider at startup and does not apply migrations itself.

The optional PostgreSQL test runs when `GROOT_TEST_POSTGRES` points to a disposable database with the Books migration already applied. The repository's `tests/storage/postgres.py` creates an isolated test cluster.
