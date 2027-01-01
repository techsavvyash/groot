# books-go

This Groot service uses Go packages. Run commands from this directory.

## Get started

A project created with `groot new` is ready for `groot dev`. After cloning a project, run `go mod download` first. The following commands also verify wiring and architecture.

```sh
groot wire
groot check
groot dev
```

Use `groot test`, `groot build` and `groot doctor` to verify and package the service. `groot run` starts the checked application. The [Groot quickstart](https://groot.techsavvyash.dev/quickstart) explains the full workflow.

## Project files

Edit `groot.yaml` for project settings. Its optional `plan` describes generation steps. Preview them with `groot plan` and apply a reviewed plan with `groot apply --expect PLAN_ID`.

Commit `.groot/state.json` with generated files. It records ownership checksums. Keep any pinned `.groot/runtime/` in Git too. After stopping `groot dev`, use `groot clean --dry-run` to preview cleanup or `groot clean` to remove only `.groot/tmp/`.

## Work on a feature

Find domain rules, application services, ports and adapters under `internal/<module>`. Native module and bootstrap declarations choose providers and transports. Keep generated wiring under Groot's control. The following example creates a feature using names that are not already in the project.

```sh
groot generate module tracking
groot generate service tracking/lookup --dry-run
groot generate service tracking/lookup
groot generate http tracking/lookup
groot wire
groot contracts export
```

Use different names if `tracking` already exists. Add MCP registrations as needed. Typed settings live with their modules. Run `groot config sync` after changing them and use `groot config validate` to check a deployment. Shared defaults are in `config/default.yaml` and local overrides belong in `config/local.yaml`. Supply secrets through the environment.

## Contracts and deployment

Use `groot routes --json`, `groot openapi --json` and `groot mcp tools --json` to inspect public contracts. `groot contracts export` writes reviewable API documents. Choose transport profiles and access policies for deployment, use a non-local listener only with an access policy, and validate configuration before production. See `AGENTS.md` for the project agent guide.

When this project contains `.groot/runtime`, that directory carries its pinned Groot runtime for portable builds. Local runtime dependencies require the referenced toolkit to remain available. Install application dependencies from the project manifests and lockfiles.

## Try Books Preview

The in-memory catalog supports one or three payments. The two HTTP operations and the MCP tool below are read-only. With `groot dev` running, use a second terminal.

```sh
curl -fsS http://127.0.0.1:8080/v1/invoices/preview \
  -H 'Content-Type: application/json' \
  -d '{"quantity":12,"unit_price_paise":10000}'
curl -fsS http://127.0.0.1:8080/v1/payment-plans
```

The total is 114,000 paise after a 6,000 paise discount. Connect an MCP client to `http://127.0.0.1:8080/mcp`. Call `preview_payment_plan` with `{"units":12,"price_paise":10000,"payments":3}` for three instalments of 38,000 paise each. No invoice is issued.

Use `groot inspect workflow invoices/preview-plan --json` to follow the operations. The [Books walkthrough](https://groot.techsavvyash.dev/books-preview) includes a live pricing change and typed extensions for both languages.

## Switch the catalog to PostgreSQL

Review `migrations/001_invoices_payment_plans.sql` and `groot migrate plan --schema public --json`. Supply `GROOT_MIGRATION_DSN` to the migration commands. Apply with `groot migrate apply --schema public --expect REVIEWED_ID` and then run `groot migrate verify --schema public`.

Start the service with `GROOT_INVOICES__CATALOG__PROVIDER=postgres` and `GROOT_INVOICES__POSTGRES__DSN` carrying a separate read-only connection. The service reads `invoices_payment_plans` and never applies migrations. Keep migration credentials out of its environment.

Run `groot test` for the default memory tests. Set `GROOT_TEST_POSTGRES` to a read-only connection to a disposable Books database with the migration applied and exactly `[1, 3]` in its catalog to include PostgreSQL. Use `groot test --provider invoices/catalog=memory` for memory alone or `groot test --provider invoices/catalog=postgres` for PostgreSQL alone. The latter and `groot test --all-providers` require the test credential. Neither uses deployment credentials.

## Package one catalog

A plain `groot build` supports either catalog. Change the selector and restart the app to switch. Use `groot build --provider invoices/catalog=memory` or `groot build --provider invoices/catalog=postgres` to package a single choice. Review `dist/groot/providers.json` and run from `dist/app`. A conflicting YAML or environment value fails startup. The PostgreSQL build still requires the read-only DSN.

## Protect Books with Heimdall

Run `groot access heimdall --json` to list five operation IDs. Review the mapping at `internal/bootstrap/heimdall.permissions.json` when you [connect a Heimdall client](https://groot.techsavvyash.dev/heimdall). The payment-plan tool also needs the invoice preview and plan splitter permissions. Refresh the contracts after enabling access.

For `groot test` on a protected starter, have your [test harness](https://groot.techsavvyash.dev/heimdall#test-a-protected-books-starter) supply `BOOKS_TEST_HTTP_SESSION` and `BOOKS_TEST_MCP_SESSION` for an isolated test backend. Both sessions need the grants for their transport. Keep session values out of source control and shell history.
