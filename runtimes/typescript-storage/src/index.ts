import * as Effect from "effect/Effect"
import * as Option from "effect/Option"
import type { SqlClient } from "effect/sql"

export class CommitUnknown extends Error {
  readonly _tag = "CommitUnknown"
  constructor() { super("Transaction commit outcome is uncertain") }
}

export class TransactionEnded extends Error {
  constructor() { super("Transaction ports are no longer active") }
}
export class NestedTransaction extends Error {
  constructor() { super("A unit of work must own the outermost transaction") }
}

type Guard = <A, E, R>(effect: Effect.Effect<A, E, R>) => Effect.Effect<A, E | TransactionEnded, R>

/**
 * Bind application-owned ports inside one native SQL transaction. Wrap the
 * adapter's port implementations with guard to reject calls outside their
 * transaction. The application receives the selected port shape.
 */
export function transaction<Ports>(client: SqlClient.SqlClient, bind: (client: SqlClient.SqlClient, guard: Guard) => Ports) {
  return function withTransaction<A, E, R>(work: (ports: Ports) => Effect.Effect<A, E, R>) {
    return Effect.gen(function* () {
      const existing = yield* Effect.serviceOption(client.transactionService)
      if (Option.isSome(existing)) return yield* Effect.fail(new NestedTransaction())
      let completed = false
      let active = true
      const body = Effect.gen(function* () {
        const captured = yield* Effect.serviceOption(client.transactionService)
        const guard: Guard = <B, F, S>(effect: Effect.Effect<B, F, S>) =>
          Effect.flatMap(Effect.serviceOption(client.transactionService), (current): Effect.Effect<B, F | TransactionEnded, S> =>
            active && Option.isSome(current) && Option.isSome(captured) && current.value === captured.value
              ? effect : Effect.fail(new TransactionEnded()))
        const result = yield* work(bind(client, guard))
        completed = true
        return result
      }).pipe(Effect.ensuring(Effect.sync(() => { active = false })))
      return yield* client.withTransaction(body).pipe(
        Effect.mapError(error => completed ? new CommitUnknown() : error),
      )
    })
  }
}

export { connectPostgres } from "./postgres.ts"
export { consume, enqueue, LeaseLost, NotReplayable, outbox } from "./outbox.ts"
export type { DeliveryFailure, EnqueueOptions, Event, Lease, Reconciliation } from "./outbox.ts"
export { InvalidEvent, relayOnce, UncertainEffect } from "./relay.ts"
export type { Queue, RelayOptions, RetryPolicy } from "./relay.ts"
export { cursorCodec, InvalidCursor, readThrough } from "./read.ts"
export type { Cache, ReadOptions, ReadScope } from "./read.ts"
