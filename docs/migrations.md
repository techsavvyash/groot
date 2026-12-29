---
title: "09 · PostgreSQL and recovery"
---

# Give a service durable storage

First define the guarantee the service needs. A saved quote might need to survive a restart. A stock reservation might also need an atomic availability check, a receipt and an event. The two examples below have different contracts.

## Start with a swappable store

Run these commands in a new [Go or Effect TypeScript service](quickstart.md). The flag `--driver postgres` selects pgx in Go and the Effect SQL PostgreSQL adapter in TypeScript. A provider's name alone has no effect on its driver.

```sh
groot generate service payments/quote
groot generate port outbound payments/payment-store
groot generate port outbound payments/refund-store
groot generate adapter outbound payments/memory --family repository \
  --implements PaymentStore,RefundStore --default
groot generate adapter outbound payments/postgres --family repository --driver postgres
groot generate http payments/quote
```

The [executable walkthrough](https://github.com/techsavvyash/groot/blob/main/tests/storage/generated.py) includes the application logic and unit tests for both languages. Save through one port and read through the other to see how they share the selected instance. The example uses a single key so that you can also check the stored value across restarts.

### Go

In `internal/payments/app/quote.go`, receive `writer outbound.PaymentStore` and `reader outbound.RefundStore` in `NewQuote`. Store both on `Quote`. In `Execute`, call `writer.Save(ctx, "invoice", value)` and check its error. Call `reader.Load(ctx, "invoice")` and handle the value, presence flag and error separately. Pass a test double for each port to the updated constructor in `quote_test.go`.

### Effect TypeScript

The starter pins the optional storage library alongside the runtime. The driver step adds `@groot/typescript-storage` to the project and updates the lock. Run `npm ci` to install the reviewed lock after applying a plan or checking out the project. A service using only memory has no PostgreSQL client dependency.

In `src/modules/payments/app/quote.ts`, acquire both ports in the service effect.

```ts
import { Effect } from "effect"
import { PaymentStore } from "../ports/outbound/payment-store.js"
import { RefundStore } from "../ports/outbound/refund-store.js"

export const QuoteService = Effect.gen(function* () {
  const writer = yield* PaymentStore
  const reader = yield* RefundStore
  return {
    execute: (value: string) => Effect.gen(function* () {
      if (value !== "read") yield* writer.save("invoice", value)
      const stored = yield* reader.load("invoice")
      if (stored === undefined) return yield* Effect.fail(new Error("no invoice"))
      return stored
    })
  }
})
```

In `test/payments-quote.test.mjs`, provide both tags with `Effect.provideService` using one in-memory fake. The test owns the Effect runner. The application service only describes the operation.

### Build and select the provider

```sh
groot wire
groot config sync
groot check
groot test
groot build
```

The generated ports store a string key and value. The PostgreSQL adapter uses a primary key and an upsert. Custom methods need their own SQL and tests. Use `--implements PaymentStore --bind --driver postgres` for one direct binding without a provider family.

With the default memory selection, run the service without a database. To activate persistent storage, apply its migration and provide the following settings at startup through the deployment environment.

| Key | Use |
| --- | --- |
| `GROOT_PAYMENTS__REPOSITORY__PROVIDER` | Set to `postgres` to select the generated adapter |
| `GROOT_PAYMENTS__POSTGRES__DSN` | Supply the service's connection secret when this adapter is selected |
| `GROOT_MIGRATION_DSN` | Supply a separate connection to the migration command using a role allowed to change the schema |

The application's selected schema must match the migration target. An unreachable database or a missing table stops acquisition. Switching providers on restart leaves the previous data in place. Plan any data transfer separately.

## Review and apply migrations

The CLI discovers project SQL in `migrations/` and adapter SQL under `internal/<module>/adapters/outbound/<adapter>/` or `src/modules/<module>/adapters/outbound/<adapter>/`. Number each directory independently. Append new files such as `002_add_reference.sql` after those already applied in that directory. The plan orders the files and reports SHA-256 checksums. Keep the application name stable because it identifies the project's migration history.

```sh
groot migrate plan --schema public --json
groot migrate status --schema public
groot migrate apply --schema public --expect "$PLAN_ID"
groot migrate verify --schema public
```

Set `PLAN_ID` to the reviewed plan's `id`. Planning is offline. Status and verification read the database without creating history. The schema must already exist. Apply takes a PostgreSQL transaction lock for that database and schema, then commits pending statements and `groot_schema_migrations` together. Concurrent runners recheck the history after acquiring the lock. Verification fails on pending or altered migrations. Restore any edited historical file from version control and append a corrective migration.

Review the SQL itself. The CLI flags changes outside its supported additive forms. For flagged work, supply `--allow-destructive`, `--schema` and `--expect` after explicit review and a recovery drill. Transaction control and commands such as `CREATE INDEX CONCURRENTLY` cannot run inside this transaction. The app never applies a migration on startup.

### Seed a new catalog

The [Books migration](https://github.com/techsavvyash/groot/blob/main/examples/books-go/migrations/001_invoices_payment_plans.sql) creates a table and inserts the two initial payment counts in one migration. The classifier accepts a literal `INSERT ... VALUES` into an unconditionally created table earlier in that same migration. Inserts into an existing table, `CREATE TABLE IF NOT EXISTS` followed by a seed, and computed inserts still require explicit review.

A second verified apply skips the recorded migration. Changing a payment count later is an operational data change. Reapplying the original seed would overwrite that decision. The [Books walkthrough](books-preview.md) runs the service with read-only catalog access and separate migration credentials.

## Keep a rollback window

The [generated-service drill](https://github.com/techsavvyash/groot/blob/main/tests/storage/generated.py) uses a private database for each language. It exercises the earlier artifact against an expanded schema, starts the replacement and checks restored data. The [cross-language drill](https://github.com/techsavvyash/groot/blob/main/tests/storage/cross.py) checks receipts and local effects after restore. Run both before relying on a particular schema transition.

1. Take a backup and restore it to an isolated database. Verify row contents, indexes, constraints and sequence positions. Record the restored database time and the elapsed recovery time.
2. Add compatible tables or columns first. Start the old binary against the expanded schema. Confirm it still reads and writes correctly.
3. Deploy the new binary. Backfill and verify data before switching readers. Keep the old representation valid for the agreed rollback period.
4. To roll back the release during that window, restore the tested application artifact and configuration. Keep the compatible additions. If a write has an uncertain outcome, look up its receipt after authorizing the caller again.
5. Retire the old format only after dependent clients and rollback requirements have been reviewed. A database restore is a separate operator decision because it may discard later writes.

## When one write has several effects

The [inventory fixture](https://github.com/techsavvyash/groot/tree/main/tests/storage) keeps application code independent of its transaction adapter. In Go, `storage.NewSQL` binds narrow ports to one SQL transaction. `storage.NewMemory` and `storage.BindMemory` provide a draft copy and matching ports in tests. In Effect, `transaction(client, bind)` acquires a native SQL transaction and supplies a guard for each port effect. The guard rejects use outside that transaction. The application authorizes, checks a version and commits the updated aggregate, retry receipt, audit entry and outbox event together. A duplicate key with a different intent fails.

Use the [shared DDL](https://github.com/techsavvyash/groot/blob/main/runtimes/go/storage/postgres.sql) as a reviewed migration for the delivery helpers in either language. It is also available from `storage.PostgresSchema()` in Go. An application supplies the publisher, its retry policy and a worker to call `Relay.RunOnce` or `relayOnce`. Publish outside the claim transaction and acknowledge only after durable confirmation. Expiring leases can cause redelivery. Preserve the event ID. A consumer can use `storage.Consume` or `consume` to commit its inbox record and local change together.

### Schedule a reminder

To send an invoice reminder after its due date, compute an absolute instant in application code. Pass it to the outbox adapter inside the transaction that records the invoice. A rollback removes both writes. The event delivered to the consumer has the same envelope as an immediate event.

In Go, import `github.com/techsavvyash/groot/runtimes/go/storage`. Inside the transaction callback, `tx` is a `*sql.Tx`, `reminder` is a `storage.Event` with a stable ID, and `due` is a `time.Time`.

```go
return storage.Enqueue(ctx, tx, reminder, storage.EnqueueOptions{
    DeliverAfter: due,
})
```

In Effect, use the transaction's SQL client. `deliverAfter` accepts an Effect `DateTime` or a JavaScript `Date`. Groot snapshots the instant when you construct the Effect and rejects invalid dates before issuing SQL.

```ts
import type { DateTime } from "effect/DateTime"
import type { SqlClient } from "effect/sql"
import { enqueue, type Event } from "@groot/typescript-storage"

function enqueueReminder(sql: SqlClient.SqlClient, reminder: Event, due: DateTime) {
  return enqueue(sql, reminder, { deliverAfter: due })
}
```

Omit the options for immediate delivery. A past time or Go's zero time also makes the event eligible on commit. Go rounds fractional microseconds up so the database cannot release an event early. Effect uses millisecond precision.

The existing `groot_outbox.available_at` column and pending index already support scheduling. Services using the shared schema need no migration. The relay checks [PostgreSQL statement time](https://www.postgresql.org/docs/current/functions-datetime.html#FUNCTIONS-DATETIME-CURRENT) when claiming work. A future event takes no lease and counts no attempts, even after a worker restarts. The first successful poll after the deadline can pick it up. Worker availability and polling frequency determine when it actually runs.

Use a separate event ID for each intended reminder. If the invoice can be paid or cancelled before the deadline, recheck its current state in the consumer before sending. The [cross-language test](https://github.com/techsavvyash/groot/blob/main/tests/storage/cross.py) schedules in each runtime, exits and checks the first claim in a fresh process.

### Retries and reconciliation

The relay reserves the final quarter of a lease, up to one second, to persist a fenced acknowledgement or failure. A publisher deadline leaves the outcome uncertain. If the database remains available and the lease is still valid, the relay writes `delivery.uncertain` before waiting for publisher cleanup. Worker loss or loss of the database before this transition can still lead to redelivery. Use a stable downstream idempotency key.

| Operator evidence | Action |
| --- | --- |
| Temporary outage | Use bounded retry with backoff before quarantine |
| Corrected, replayable quarantined event | Use `Outbox.Replay` with an authorized operator and a reason |
| External effect may have occurred | Record `ErrUncertainEffect`, quarantine and check the downstream provider before deciding |
| Provider confirms the effect happened | `Reconcile` with `ConfirmedApplied` completes it and prevents replay |
| Provider confirms it never happened | `Reconcile` with `ConfirmedNotApplied` audits the decision and allows the same event ID to run again |

This provides local atomicity. A remote provider must supply its own idempotency or reconciliation evidence. The service owns operator authentication and authorization.

For projections, scope each read by workspace, caller visibility, query, filters and projection version. The Go `CursorCodec` and Effect `cursorCodec` sign an expiring position. Put only non-sensitive sort keys in a cursor because its contents remain visible. `ReadThrough` and `readThrough` use the same scope for caching. Choose a finite TTL and bypass the cache for sensitive or immediately consistent reads. The backing read remains available during a cache failure.

[Architecture guarantees](architecture.md) · [Provider selection](providers.md) · [Verification](implementation.md)
