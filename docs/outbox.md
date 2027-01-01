---
title: "Outbox and delivery"
---

# Schedule a durable event

A reminder should survive a restart and disappear if the invoice write rolls back. Write an outbox row inside the same [database transaction](transactions.md) as the invoice. A separate relay can send the reminder after commit.

## Prepare the outbox

Include the [shared PostgreSQL schema](https://github.com/techsavvyash/groot/blob/main/runtimes/go/storage/postgres.sql) in a reviewed [migration](migrations.md#review-and-apply-migrations). Go adapters can also read the DDL with `storage.PostgresSchema()`. Generating a key-value adapter alone does not create the queue or run a relay.

Assign one stable event ID to each intended reminder. Use the same ID for delivery attempts. A later reminder for the same invoice needs its own ID.

## Choose the earliest delivery time

The helpers below belong in your outbound adapter. Compute `due` as an absolute instant and pass it into the transaction that writes the invoice. Omit the scheduling options for immediate eligibility after commit.

### Go

```go
return storage.Enqueue(ctx, tx, reminder, storage.EnqueueOptions{
	DeliverAfter: due,
})
```

`tx` is the existing `*sql.Tx`. `reminder` is a `storage.Event` and `due` is a `time.Time`. Import `github.com/techsavvyash/groot/runtimes/go/storage`.

### Effect TypeScript

```typescript
import { enqueue, type Event } from "@groot/typescript-storage"
import type { SqlClient } from "effect/sql"

function schedule(sql: SqlClient.SqlClient, reminder: Event, due: Date) {
  return enqueue(sql, reminder, { deliverAfter: due })
}
```

Run the returned Effect in the transaction. The adapter accepts a JavaScript `Date` or an Effect `DateTime`.

## Deliver and retry

The scheduled time is the earliest claim time. Actual delivery also depends on relay polling and publisher availability. The application supplies the relay worker, publisher and retry policy. Delivery can repeat if a worker loses its acknowledgement.

| Situation | What to do |
| --- | --- |
| The write rolled back | Verify there is no eligible event. |
| A worker received the same event twice | Deduplicate on the stable event ID in the consumer. |
| An external provider timed out after accepting a request | Reconcile against the provider before replaying. |
| A quarantined event can safely run again | Record the operator and reason before an authorized replay. |

Consult the [delivery and reconciliation guide](migrations.md#retries-and-reconciliation) and the [Go](https://github.com/techsavvyash/groot/blob/main/runtimes/go/storage/relay.go) or [Effect](https://github.com/techsavvyash/groot/blob/main/runtimes/typescript-storage/src/relay.ts) relay implementation.

## Test the schedule

Use a disposable database. Verify that rollback leaves no message, a future event is unavailable before its due time and a second delivery cannot apply the same business change twice. The [cross-language fixture](transactions.md#run-the-reference-case) includes both runtime implementations.
