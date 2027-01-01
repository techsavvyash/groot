---
title: "Transactions"
---

# Commit related writes together

Consider a stock reservation. It changes the available quantity, records the caller's request and appends an event. If the event write fails, the caller must be able to retry without consuming the same stock twice.

Groot provides transaction helpers for adapters. You decide which writes belong in the transaction and how to recover an uncertain result.

## Define the application boundary

Give the service a unit of work. Its callback receives only the operations allowed during that transaction. The [Go reservation](https://github.com/techsavvyash/groot/blob/main/tests/storage/go/inventory/command.go) and [Effect reservation](https://github.com/techsavvyash/groot/blob/main/tests/storage/typescript/command.ts) follow the same steps.

1. Authorize the request and derive a key scoped to the workspace, actor, operation and caller's idempotency key.
2. Lock the key and look up a durable receipt. Reuse the saved result if the same request was already committed. Reject a different request with the same key.
3. Check the stock and its version, then write the new quantity.
4. Save the receipt, write the audit record and append an [outbox event](outbox.md) before returning success.

Do remote work after commit. A database rollback cannot undo an external notification.

## Bind the Go adapter

In the adapter, use `storage.NewSQL` to give each callback ports backed by one `*sql.Tx`. This excerpt uses the inventory fixture's `Transaction` interface and `postgresTransaction` adapter.

```go
unit := storage.NewSQL[Transaction](
	db,
	sql.TxOptions{Isolation: sql.LevelReadCommitted},
	func(tx *sql.Tx) Transaction { return postgresTransaction{tx} },
)
```

Call `unit.With(ctx, work)`. An error returned by `work` aborts the transaction. Never retain callback ports after it returns. The [PostgreSQL implementation](https://github.com/techsavvyash/groot/blob/main/tests/storage/go/inventory/postgres.go) shows the full binding. For an in-memory implementation, use `storage.NewMemory` with a clone function and `storage.BindMemory` to expose the same capabilities.

## Bind the Effect adapter

Projects with a generated PostgreSQL adapter include `@groot/typescript-storage`. Its `transaction` helper receives a SQL client and a function that binds application ports. Wrap each operation in the provided guard so a captured operation cannot run after its transaction ends.

```typescript
import { transaction } from "@groot/typescript-storage"

const withTransaction = transaction(sql, (client, guard) => {
  const bound = ports(client)
  return {
    appendEvent: (event: Event) => guard(bound.appendEvent(event))
  }
})
```

Here `ports` and `Event` come from the inventory example. See [the full binding](https://github.com/techsavvyash/groot/blob/main/tests/storage/typescript/postgres.ts) for the remaining operations and the application-facing error mapping.

## Handle an uncertain commit

A lost commit acknowledgement can mean the database already accepted the write. On `storage.ErrCommitUnknown` in Go or `CommitUnknown` in Effect, read the receipt in a fresh transaction before repeating the command. Return the recorded result if the key and request match.

## Run the reference case

From a Groot **source checkout** with repository dependencies installed, use the [storage test instructions](implementation.md) and a disposable PostgreSQL server. The following command compares the Go and TypeScript implementations.

```sh
python3 tests/storage/cross.py --language both
```

For a single key-value store without several related writes, start with [the smaller adapter example](adapters.md).
