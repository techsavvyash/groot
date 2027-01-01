---
title: "Books tutorial"
---

# Books Preview from end to end

A customer orders twelve items at ₹100 each. HTTP quotes ₹1,140 after a 5% discount. An MCP client can ask for a payment schedule and get three instalments of ₹380. Both answers come from the same pricing rule.

Choose [`books-go`](https://github.com/techsavvyash/groot/tree/main/examples/books-go) for Go or [`books-ts`](https://github.com/techsavvyash/groot/tree/main/examples/books-ts) for Effect TypeScript. Each project runs independently. Follow the [checkout instructions](https://github.com/techsavvyash/groot/tree/main/examples) to work on the examples in place, or scaffold fresh copies below.

Previewing a price or a schedule never issues an invoice, takes a payment or changes a ledger. You can run every example through section 5 without a database.

## Try both in one command

With [Groot installed](quickstart.md), run this from the Groot checkout. It requires Python 3.9 or newer and the Go and Node.js toolchains.

```sh
python3 tests/books/parity.py --cli "$(command -v groot)"
```

The command scaffolds both projects in a temporary directory, builds them and runs their packaged services on free loopback ports. It sends real requests over HTTP and both MCP transports, compares totals and closes the services. It removes the temporary projects on exit. Use the next steps to keep your own editable copies.

## 1. Start both services

[Install Groot](quickstart.md) once. Run these commands in a directory where you want two new projects.

```sh
groot templates
groot new books-go --lang go --template books
groot new books-ts --lang typescript --template books
```

Groot installs the project dependencies, pins the runtime and prepares the wiring and contracts. You can run both services with the released CLI. If you see separate manifests, keep them together until you [migrate the project](quickstart.md#upgrade-an-existing-project).

With the [development CLI](quickstart.md#using-go), each project has one `groot.yaml` containing settings and its plan. Commit `.groot/state.json` with the generated source. `groot clean` removes [disposable files](quickstart.md#project-files-and-cleanup) in `.groot/tmp/`. You can move a project outside the Groot checkout. Keep its pinned runtime and lockfiles in version control.

Start the Go app in one terminal.

```sh
cd books-go
GROOT_ADDR=127.0.0.1:8080 groot dev
```

Start the Effect app in another terminal from the same parent directory.

```sh
cd books-ts
GROOT_ADDR=127.0.0.1:8081 groot dev
```

The local examples have no access policy. Keep them on loopback. After both report ready, run the [comparison client](https://github.com/techsavvyash/groot/blob/main/examples/compare.mjs) from a Groot checkout with Node.js 22.19 or later.

```sh
node examples/compare.mjs
```

The client sends real HTTP requests, initializes MCP, lists tools and compares the results. To use other ports, pass the Go and Effect port numbers in that order. The following sections also work with just one running app.

### Review the files before creating a project

Each example has its own `groot.yaml`. Copy the [Go declaration](https://github.com/techsavvyash/groot/blob/main/examples/books-go/groot.yaml) or [TypeScript declaration](https://github.com/techsavvyash/groot/blob/main/examples/books-ts/groot.yaml) into an empty directory to [review a plan before creating a project](planning.md). Both support either target language. Replace `REVIEWED_ID` with the ID you approved.

```sh
groot plan groot.yaml --project accounts --lang typescript --json
groot apply groot.yaml --project accounts --lang typescript --expect REVIEWED_ID
cd accounts
groot plan --json
```

The last plan has no file changes. For a Go service, use `--lang go --module example.org/team/accounts` on both commands. The declaration chooses the project structure, services, ports, providers, routes and tools. The `books` template supplies the actual domain code, tests and migration. A generic declaration cannot infer a discount policy.

## 2. Find the business rule

Start with the source inside `internal/invoices` in Go or `src/modules/invoices` in TypeScript.

| Change | Go | Effect TypeScript |
| --- | --- | --- |
| Pricing and input bounds | `domain/price.go` | `domain/price.ts` |
| Preview and payment orchestration | `app/preview.go`, `app/plans.go` | `app/preview.ts`, `app/plans.ts` |
| Capabilities consumed by handlers | `ports/inbound` | `ports/inbound` |
| Catalog boundary | `ports/outbound/plan-store.go` | `ports/outbound/plan-store.ts` |
| Provider declarations | `services.go` | `services.ts` |
| Domain failures exposed by adapters | `errors.go` | `errors.ts` |
| Workflow and storage evidence | `groot.model.yaml` | `groot.model.yaml` |

The domain uses integer paise. A quantity from 1 through 100,000 and a unit price from 1 through 1,000,000,000 paise keep the subtotal exact in both languages. At ten units or more, the discount is the subtotal divided by 20 rounded down. The payment service puts any division remainder in the first instalment. Splitting 101 paise three ways produces `[35, 33, 33]`. A two-paise total cannot fund three positive instalments.

The two transports share one preview provider. One plans provider implements `PlanLister` and `PlanSplitter`. The HTTP list handler has access to listing. The MCP tool has access to splitting and previewing. Both reach the catalog through `PlanStore`. The [provider guide](providers.md) explains why an extra binding does not create an extra provider instance.

## 3. Expose HTTP

Run these requests against port 8080. Substitute 8081 to exercise the Effect service.

```sh
curl -fsS http://127.0.0.1:8080/v1/invoices/preview \
  -H 'Content-Type: application/json' \
  -d '{"quantity":12,"unit_price_paise":10000}'
curl -fsS http://127.0.0.1:8080/v1/payment-plans
```

The preview response has three integer fields.

```json
{"subtotal_paise":120000,"discount_paise":6000,"total_paise":114000}
```

The independent GET handler returns `{"counts":[1,3]}`. The POST operation belongs to the invoices controller. Look in `adapters/inbound/httpapi` in Go or `adapters/inbound/http` in Effect for methods, paths, schemas and handlers.

Try zero for `quantity`. Both hosts return HTTP 422 and `{"code":"groot.invalid_request","message":"Invalid request"}`. Field names are case-sensitive. The preview accepts `12`, `12.0` and `1.2e1` as twelve units. It rejects `12.00000000000000001`, even though a normal JavaScript parser would round this to twelve.

| Input or failure | HTTP status | Code |
| --- | --- | --- |
| Empty or malformed JSON | 400 | `groot.invalid_request` |
| Body over the default 1 MiB limit | 413 | `groot.invalid_request` |
| A `text/plain` body | 415 | `groot.invalid_request` |
| Missing, extra, fractional or out-of-range values | 422 | `groot.invalid_request` |
| Unavailable catalog on the list operation | 503 | `invoices.plan_store_unavailable` |

Pricing remains available when a running service loses access to the catalog.

Inspect `/openapi.json` on each host. Compare it with the exported [Go OpenAPI document](https://github.com/techsavvyash/groot/blob/main/examples/books-go/api/openapi.json) or [Effect OpenAPI document](https://github.com/techsavvyash/groot/blob/main/examples/books-ts/api/openapi.json). Your project name appears in the API title.

## 4. Compose two services in MCP

Connect an MCP client over Streamable HTTP to `http://127.0.0.1:8080/mcp`. To use stdio, launch `groot run --transport mcp --mcp-mode stdio` in the project directory as the client's server process.

Call `preview_payment_plan` with these arguments.

```json
{"units":12,"price_paise":10000,"payments":3}
```

The tool returns this structured content.

```json
{"total_paise":114000,"instalments_paise":[38000,38000,38000]}
```

The payments controller in `adapters/inbound/mcp` converts the tool arguments, calls `Preview`, then asks `PlanSplitter` to split the total. Choosing two payments against the default catalog returns `isError: true` and `_meta["groot.dev/code"]` equal to `invoices.plan_unavailable`. The public [Go tool contract](https://github.com/techsavvyash/groot/blob/main/examples/books-go/api/mcp.json) and [Effect tool contract](https://github.com/techsavvyash/groot/blob/main/examples/books-ts/api/mcp.json) include the declared failures.

Try omitting `units` from the argument object. Both services return a tool error with code `groot.invalid_request` and no structured payment schedule. JSON-RPC expects `arguments` to be an object. An array fails with code `-32602`. These checks run over both HTTP and stdio.

## 5. Change the application

While `groot dev` runs, change `subtotal / 20` to `subtotal / 10` in the pricing file. The same HTTP request now totals 108,000 paise. The tool returns three instalments of 36,000. Restore the original rule before running the unchanged tests. A forbidden domain import such as `net/http` or `node:fs` produces `GRT101` and leaves the last healthy revision running.

### Inspect live requests

With `groot dev` running, open a second terminal in the same project. Try the successful three-payment call, the unavailable two-payment plan and a request with a missing `units` field. Then inspect the last minute of activity.

```sh
groot inspect service invoices/preview --live --json
groot inspect service invoices/preview-plan --live --json
```

If those were the only tool calls, `preview-plan` shows one success and two rejections. The error counts distinguish `invoices.plan_unavailable` from `groot.invalid_request`. The HTTP preview has its own counters. The [local report](queries.md#inspect-recent-operations) keeps counts and timing estimates without recording invoice arguments.

### Time a real edit

From the Groot checkout, run the following command to measure both implementations on your machine. It creates temporary projects. Your own pricing files stay untouched.

```sh
python3 tests/books/iteration.py --cli "$(command -v groot)"
```

`new` measures project creation. `ready` measures the wait from starting `groot dev` to the first working HTTP preview. The edit timer ends when HTTP and MCP both return the new price. The test also introduces a forbidden import, a broken workflow and a stale OpenAPI document, checks that the previous revision keeps serving requests and restores the original price. In TypeScript it also verifies that a `posttypecheck` hook cannot replace a reviewed OpenAPI file in the candidate.

### Extend the service

For a permanent change, add another controller method and a tool. Run these commands from either project.

```sh
groot generate http invoices/estimate --uses Preview \
  --controller Invoices --method POST --path /v1/invoices/estimate
groot generate mcp invoices/available --uses PlanLister --name available_plans
groot wire
groot contracts export
groot contracts check
```

The generator derives the new wire format from the port signature. POST `{"quantity":12,"unit_paise":10000}` to `/v1/invoices/estimate` for `{"result":{"subtotal":120000,"discount":6000,"total":114000}}`. Call `available_plans` with `{}` for `{"result":[1,3]}`. The original contracts remain unchanged. Give a custom public vocabulary or a multi-service composition its own explicit handler, as the preview tool does.

Review the `plan` in `groot.yaml` alongside any native changes. The [full IR](ir-v2.md) flags workflows as incomplete until the new operations have workflow declarations. An earlier claim of complete coverage cannot silently cover a new route.

### Recover from a missing generated file

If `groot check --json` reports `GRT201` for `cmd/service/wire_gen.go` or `src/bootstrap/composition.generated.ts`, run `groot wire`. The [repair checks](generation.md#repair-missing-wiring) run against the reconstructed project before your checkout changes. A broken workflow still fails validation. Fix its operation reference and retry.

## 6. Switch to PostgreSQL

The memory catalog is the default. To try durable storage, use a disposable PostgreSQL database and inspect `migrations/001_invoices_payment_plans.sql`. The migration creates a table with a primary key on `payments`, restricts counts to 1 through 120 and seeds 1 and 3. Reapplying a verified migration leaves subsequent catalog edits intact.

```sh
groot migrate plan --schema public --json
# Supply GROOT_MIGRATION_DSN to the migration commands using your secret manager.
groot migrate apply --schema public --expect REVIEWED_ID
groot migrate verify --schema public
```

Give the application a separate role with schema access and `SELECT` on `invoices_payment_plans`. Supply its DSN in `GROOT_INVOICES__POSTGRES__DSN`, remove the migration credential from the service environment and restart.

```sh
GROOT_INVOICES__CATALOG__PROVIDER=postgres groot run
```

### Package a single catalog

In either project, `groot build` lets the same artifact use memory or PostgreSQL at startup. A config change takes effect on restart. To distribute only the memory implementation, run the following commands with the current CLI from `main`.

```sh
groot build --provider invoices/catalog=memory
groot doctor
cat dist/groot/providers.json
```

For PostgreSQL, use `groot build --provider invoices/catalog=postgres`. Start the app from `dist/app` with the read-only DSN. Its selector already defaults to PostgreSQL. Omit or update the memory setting if mounting the example's configuration directory. See [fixed provider builds](providers.md#fix-a-provider-at-build-time) for multiple families and mixed deployments.

### Test each provider

For a database-free run, use `groot test --provider invoices/catalog=memory`. To test PostgreSQL, supply `GROOT_TEST_POSTGRES` with a read-only connection to a disposable database seeded with exactly `[1, 3]`. Run the following before editing that catalog.

```sh
groot test --provider invoices/catalog=postgres
groot test --all-providers
```

Both starters run the HTTP and MCP scenarios against the selected provider. An explicit PostgreSQL run fails if the test credential is missing. It never borrows the service or migration credential. With no provider selected, `groot test` exercises memory and includes PostgreSQL when the test credential is present.

Use a separate database or schema for `books-go` and `books-ts`. Their migration SQL is identical, but each project name owns a separate migration history. Review each project's plan ID before applying it. If you already have a database for a project called `books`, keep that project name when reusing its history.

The [integration test](https://github.com/techsavvyash/groot/blob/main/tests/books/parity.py) exercises both cases. With `--projects examples --postgres`, it runs the two checked-in projects against separate databases. With `--postgres` alone, it scaffolds both languages as `books` and verifies that they can share one migration history. The service never applies migrations during startup. See [storage and migrations](migrations.md) for deployment and recovery.

## From preview to a hosted Books service

The starter runs on loopback and previews prices. When adding sign-in or issuing real invoices, make these decisions in the service that owns those operations.

| Books use case | Groot support | What the application supplies |
| --- | --- | --- |
| Sign-in, refresh, a shared invoice or a webhook | [Mark operations `@public`](heimdall.md#let-an-operation-run-without-a-session) | Validate the appropriate credential, share token or signed webhook, including expiry and replay checks. |
| Browser sessions | [HttpOnly cookie helpers](heimdall.md#sign-in-refresh-and-log-out) | Choose trusted browser origins, issue, rotate and revoke session handles. |
| Hosted assistant sign-in | [MCP discovery and token introspection](heimdall.md#connect-a-hosted-mcp-assistant) | Configure an authorization server, client IDs and scopes, then link the verified account to a live session. |
| A missing invoice, duplicate number, stale edit or excessive discount | [404, 409, 412 and typed details](contracts.md#public-failures) | Declare each error on the handler and supply only the safe detail values, such as `limit`. |
| Highlight a rejected form field | [Validation paths](contracts.md#validation-fields) | Match paths to controls and fall back to a form-level alert if the path is absent. |
| Team, role and screen permissions | [Read the verified Heimdall actor](heimdall.md#call-heimdall-as-the-signed-in-person) | Call the SDK through the same client that authenticated this request. |
| Multiple businesses in one deployment | [Request-selected workspace](heimdall.md#select-a-workspace-per-request) | Use the verified workspace in repository queries and cache keys. Check access to the invoice itself. |
| Browser app on a separate origin | [Host middleware and CORS](hosting.md#use-a-separate-browser-origin) | List trusted origins and keep the cookie and workspace checks enabled. |
| Bill attachments and template imports | [Per-route body limits and deadlines](hosting.md#set-limits-per-route) | Register the upload path and budget for the full request, including multipart overhead. |
| Payment reminders | [Scheduled outbox delivery](migrations.md#schedule-a-reminder) | Enqueue in the invoice transaction. Recheck that payment is still due before sending. |

## 7. Verify and ship

```sh
groot inspect --full --json
groot inspect workflow invoices/preview-plan --json
groot storage check
groot check --json
groot test
groot build
groot doctor --json
```

The unmodified starter has three operations, three declared workflows and one store. Its IR has no diagnostics or incomplete sections. Coverage refers to the declared application model. It cannot prove that an arbitrary change to the business logic is correct.

Move `dist/app` out of the checkout. Run `./service` for Go or `node index.js` for Effect from the copied directory. Keep `dist/contracts` and `dist/groot` for API review, provenance and compatibility checks.

The [original design sketch](https://github.com/techsavvyash/groot/blob/4bbb1bb/docs/books-preview.md) records the earlier proposal. The current developer path is exercised by the [Books acceptance suite](https://github.com/techsavvyash/groot/tree/main/tests/books).

[Design overview](design.md) · [Architecture](architecture.md) · [Generation and delivery](generation.md)
